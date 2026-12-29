package visitors

import (
	"archive/zip"
	"bytes"
	"embed"
	"io"
	"io/fs"
)

//go:embed samples
var samples embed.FS

// Sample zips one of my own small apps, for people who want to try this without
// an app at hand. It then goes through the same checks as any other upload.
func Sample(name string) (title string, file io.Reader, err error) {
	title = map[string]string{"drawing": "Drawing board", "guestbook": "Guestbook", "login": "Fake sign-in page"}[name]
	if title == "" {
		return "", nil, Refusal{"There's no sample with that name"}
	}
	dir, err := fs.Sub(samples, "samples/"+name)
	if err != nil {
		return "", nil, err
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	if err := z.AddFS(dir); err != nil {
		return "", nil, err
	}
	return title, &b, z.Close()
}
