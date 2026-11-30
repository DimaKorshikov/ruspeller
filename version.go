package ruspell

const (
	// Version is the semantic version of the ruspell library.
	Version = "0.1.1"

	// ABIVersion reserves the C-ABI contract version (to be exported by capi/libruspell starting in v0.3.0).
	// It is only incremented on breaking C-ABI changes.
	ABIVersion = 1

	// ModelSchemaVersion is the binary/manifest frequency model schema version supported by this engine.
	ModelSchemaVersion = 1
)
