FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
RUN CGO_ENABLED=0 go build -o /out/app ./cmd/app

# The docker command is all we need to build and run projects.
FROM docker:29-cli
RUN apk add --no-cache git
COPY --from=build /out/app /usr/local/bin/app
WORKDIR /data
ENTRYPOINT []
CMD ["app"]
