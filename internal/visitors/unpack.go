package visitors

import (
	"archive/tar"
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	maxUpload   = 10 << 20  // the zip file
	maxUnpacked = 50 << 20  // what's inside it
	maxFiles    = 2000      // in the zip file
	maxBuilt    = 400 << 20 // the app after its build, with its packages
	maxBuiltNum = 60_000    // files in the app after its build
)

// problem is something the visitor can fix, so we show them the text.
type problem string

func (p problem) Error() string { return string(p) }

var githubLink = regexp.MustCompile(`^https://github\.com/([\w.-]+)/([\w.-]+?)(?:\.git)?/?$`)

var github = &http.Client{Timeout: 30 * time.Second}

// download gets a public GitHub repository as a zip file.
func download(ctx context.Context, link string, to io.Writer) error {
	m := githubLink.FindStringSubmatch(strings.TrimSpace(link))
	if m == nil || strings.Trim(m[1], ".") == "" || strings.Trim(m[2], ".") == "" {
		return problem("The link should look like https://github.com/someone/project")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://codeload.github.com/"+m[1]+"/"+m[2]+"/zip/HEAD", nil)
	if err != nil {
		return err
	}
	res, err := github.Do(req)
	if err != nil {
		return problem("GitHub didn't answer. Try again in a minute")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return problem("I couldn't find that repository. It must be public")
	}
	n, err := io.Copy(to, io.LimitReader(res.Body, maxUpload+1))
	if err != nil {
		return problem("The download from GitHub stopped halfway. Try again")
	}
	if n > maxUpload {
		return problem("That repository is larger than 10 MB")
	}
	return nil
}

// skip names things we never want: other computers' packages and leftovers.
func skip(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		switch part {
		case "node_modules", ".git", "__MACOSX", ".DS_Store":
			return true
		}
	}
	return false
}

// unzip unpacks an upload into a folder. os.Root makes sure that no name in the
// zip file, however strange, can write outside it.
func unzip(file string, dir *os.Root) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return problem("That isn't a zip file I can open")
	}
	defer z.Close()

	var files []*zip.File
	top := "" // most zip files hold one folder with everything in it
	for _, f := range z.File {
		if skip(f.Name) || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if !fs.ValidPath(f.Name) || strings.Contains(f.Name, `\`) {
			return problem("The zip file contains a file name that isn't allowed")
		}
		if !f.Mode().IsRegular() {
			return problem(fmt.Sprintf("%s is a link or a special file. Only normal files are allowed", f.Name))
		}
		first, _, inFolder := strings.Cut(f.Name, "/")
		if !inFolder {
			first = ""
		}
		if len(files) == 0 {
			top = first
		} else if top != first {
			top = ""
		}
		files = append(files, f)
	}
	switch {
	case len(files) == 0:
		return problem("The zip file is empty")
	case len(files) > maxFiles:
		return problem(fmt.Sprintf("That's more than %d files. Leave out what the app doesn't need", maxFiles))
	}
	left := int64(maxUnpacked)
	for _, f := range files {
		name := f.Name
		if top != "" {
			name = strings.TrimPrefix(name, top+"/")
		}
		n, err := unzipOne(f, dir, name, left)
		if err != nil {
			return err
		}
		if left -= n; left <= 0 {
			return problem("The files are larger than 50 MB once unpacked")
		}
	}
	return nil
}

func unzipOne(f *zip.File, dir *os.Root, name string, limit int64) (int64, error) {
	in, err := f.Open()
	if err != nil {
		return 0, problem("The zip file is damaged")
	}
	defer in.Close()
	if err := dir.MkdirAll(path.Dir(name), 0o755); err != nil {
		return 0, problem("The zip file contains a file name that isn't allowed")
	}
	out, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, problem("The zip file contains the same file twice, or a name that isn't allowed")
	}
	defer out.Close()
	// Count what really comes out. The size a zip file claims can be a lie.
	n, err := io.Copy(out, io.LimitReader(in, limit))
	if err != nil {
		return n, problem("The zip file is damaged")
	}
	return n, out.Close()
}

// pack writes a folder as a tar file, which is how code enters the box.
func pack(dir fs.FS, w io.Writer) error {
	t := tar.NewWriter(w)
	err := fs.WalkDir(dir, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := t.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: info.Size(), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		f, err := dir.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(t, f)
		return err
	})
	return errors.Join(err, t.Close())
}

var errNotTar = problem("The build didn't finish properly")

// readTar goes through what came out of a box. The visitor's code could have
// written anything there, so we accept plain files, folders and links and
// nothing else.
func readTar(r io.Reader, most int64, each func(*tar.Header, io.Reader) error) error {
	t, left := tar.NewReader(io.LimitReader(r, 2*maxBuilt)), most
	for n := 0; ; n++ {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			if n == 0 {
				return errNotTar
			}
			return nil
		}
		if err != nil {
			return errNotTar
		}
		name := path.Clean(h.Name)
		if name == "." {
			continue
		}
		if !fs.ValidPath(name) {
			return errNotTar
		}
		if left -= h.Size; h.Size < 0 || left < 0 || n > maxBuiltNum {
			return problem(fmt.Sprintf("The finished app is larger than %d MB", most>>20))
		}
		clean := &tar.Header{Name: name, Size: h.Size, Typeflag: h.Typeflag, Uid: boxUser, Gid: boxUser, Mode: 0o644 | h.Mode&0o111}
		switch h.Typeflag {
		case tar.TypeReg:
		case tar.TypeDir:
			clean.Mode = 0o755
		case tar.TypeSymlink, tar.TypeLink:
			clean.Linkname, clean.Size = h.Linkname, 0
		default:
			return errNotTar
		}
		if err := each(clean, t); err != nil {
			return err
		}
	}
}

// saveApp copies a built app into a clean tar file.
func saveApp(r io.Reader, file string) error {
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer f.Close()
	t := tar.NewWriter(f)
	if err := readTar(r, maxBuilt, func(h *tar.Header, body io.Reader) error {
		if err := t.WriteHeader(h); err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			return nil
		}
		_, err := io.Copy(t, body)
		return err
	}); err != nil {
		return err
	}
	return errors.Join(t.Close(), f.Close())
}

// saveSite unpacks a built website. A website is only files, so links go.
func saveSite(r io.Reader, dir *os.Root) error {
	return readTar(r, maxUnpacked, func(h *tar.Header, body io.Reader) error {
		if h.Typeflag != tar.TypeReg {
			return nil
		}
		if err := dir.MkdirAll(path.Dir(h.Name), 0o755); err != nil {
			return errNotTar
		}
		f, err := dir.OpenFile(h.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return errNotTar
		}
		defer f.Close()
		_, err = io.Copy(f, body)
		return err
	})
}
