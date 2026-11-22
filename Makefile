.PHONY: build build-native-linux web test dev clean

web:
	npm ci --prefix web
	npm run build --prefix web
	node scripts/embed-web.mjs

build: web
	mkdir -p bin
	go build -trimpath -o bin/avda ./cmd/avda
	go build -trimpath -o bin/avda-mcp ./cmd/avda-mcp
	go build -trimpath -o bin/avda-skills ./cmd/avda-skills

# Build the server for the Debian x86_64 validation host. Uses the checked-in
# embedded UI bundle and does not install or invoke npm.
build-native-linux:
	mkdir -p bin
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/avda-linux-amd64 ./cmd/avda
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/avda-mcp-linux-amd64 ./cmd/avda-mcp
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/avda-skills-linux-amd64 ./cmd/avda-skills

test:
	go test ./...
	npm run build --prefix web

dev:
	go run ./cmd/avda

clean:
	rm -rf bin web/dist
	find internal/webui/assets -mindepth 1 ! -name .keep -delete
