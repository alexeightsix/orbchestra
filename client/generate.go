package client

// The routes in ../runtime/api.go describe the API. From them comes openapi.json, and from that
// api/api.go. Run `go generate ./...` after changing a route.

//go:generate sh -c "go run .. schema >openapi.json"
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config api/config.yaml openapi.json
