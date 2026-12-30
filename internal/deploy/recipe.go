package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"deploy-platform/internal/docker"
)

// A static site is served by Caddy. Unknown paths get index.html, so apps that
// handle their own addresses in the browser work too.
const caddy = `FROM caddy:2-alpine
COPY <<EOF /etc/caddy/Caddyfile
{
	admin off
}
:{\$PORT} {
	root * /srv
	encode zstd gzip
	try_files {path} {path}/index.html /index.html
	file_server
}
EOF
`

// writeRecipe makes sure the folder has a Dockerfile. If the project brings its
// own, we use that. Otherwise we work out what kind of project it is.
func writeRecipe(dir string) (string, error) {
	if !exists(dir, ".dockerignore") {
		if err := write(dir, ".dockerignore", ".git\nnode_modules\n.env\n"); err != nil {
			return "", err
		}
	}
	if exists(dir, "Dockerfile") {
		return "Found a Dockerfile", nil
	}
	if exists(dir, "package.json") {
		b, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return "", err
		}
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if err := json.Unmarshal(b, &pkg); err != nil {
			return "", fmt.Errorf("package.json isn't valid: %w", err)
		}
		install := "npm install"
		if exists(dir, "package-lock.json") {
			install = "npm ci"
		}
		// A new volume copies the owner of this folder, so the app may write in it.
		folder := "RUN mkdir -p " + docker.StoragePath + " && chown node " + docker.StoragePath + "\n"
		base := "FROM node:22-alpine%s\nWORKDIR /app\nCOPY package*.json ./\nRUN " + install + "\nCOPY . .\nRUN npm run build --if-present\n"
		if pkg.Scripts["start"] != "" {
			return "Found a Node.js app", write(dir, "Dockerfile", fmt.Sprintf(base, "")+folder+"ENV NODE_ENV=production\nUSER node\nCMD [\"npm\", \"start\"]\n")
		}
		if pkg.Scripts["build"] != "" {
			return "Found a website that needs building", write(dir, "Dockerfile", fmt.Sprintf(base, " AS build")+
				"RUN for d in dist build out; do if [ -f $d/index.html ]; then mv $d /site; exit 0; fi; done; echo 'No index.html in dist, build or out'; exit 1\n"+
				caddy+"COPY --from=build /site /srv\n")
		}
		return "", errors.New(`package.json needs a "start" or a "build" script`)
	}
	if exists(dir, "index.html") {
		return "Found a plain website", write(dir, "Dockerfile", caddy+"COPY . /srv\nRUN rm -f /srv/Dockerfile /srv/.dockerignore\n")
	}
	return "", errors.New("couldn't tell what kind of project this is. Add a Dockerfile, a package.json or an index.html")
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func write(dir, name, text string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)
}
