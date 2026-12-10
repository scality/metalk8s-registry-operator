package charts

import _ "embed"

//go:embed registry-server.yaml
var RegistryServerManifests []byte

//go:embed registry-server-metrics.yaml
var RegistryServerMetricsManifests []byte
