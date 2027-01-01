set -eu

image=golang:1.26.12-bookworm
docker run --rm -e GOMAXPROCS=2 -v "$PWD/proto:/src/proto" -w /src "$image" sh -ec '
    apt-get -qq update
    apt-get -qq install --no-install-recommends -y protobuf-compiler=3.21.12-3+deb12u1
    go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
    go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
    protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative proto/payment/v1/payment.proto
    sed -i -E "s@[[:blank:]]*//.*\$@@" proto/payment/v1/*.pb.go
    gofmt -s -w proto/payment/v1/*.pb.go
    chown "$1:$2" proto/payment/v1/*.pb.go
' sh "$(id -u)" "$(id -g)"
