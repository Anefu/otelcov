module github.com/Anefu/otelcov/pkg/plugin

// otelcov's stage plugin protocol (decision 67): what a plugin links to talk
// to otelcov. Its requirements are kept to the lowest versions a plugin
// build links (decision 76).
go 1.24.0

require (
	github.com/hashicorp/go-hclog v1.6.3
	github.com/hashicorp/go-plugin v1.8.0
	google.golang.org/grpc v1.74.2
	google.golang.org/protobuf v1.36.6
)

