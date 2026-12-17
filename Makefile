.PHONY: build test check smoke clean

build:
	go build -trimpath -o bin/kb-chat ./cmd/kb-chat

test:
	go test -race ./...

check:
	go vet ./...

smoke: build
	./bin/kb-chat smoke

clean:
	rm -rf bin
