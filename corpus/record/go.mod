module github.com/mech-machina/machina-sdk-go/corpus/record

go 1.26.0

toolchain go1.26.9

require (
	connectrpc.com/connect v1.19.0
	github.com/mech-machina/machina-sdk-go/corpus/relay v0.7.1
	google.golang.org/protobuf v1.36.12
)

require google.golang.org/genproto/googleapis/rpc v0.0.0-20261005182115-fad411399dd8

replace github.com/mech-machina/machina-sdk-go/corpus/relay => ../relay
