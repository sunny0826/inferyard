package inferyard

import "embed"

//go:embed benchmarks/catalog.json benchmarks/bundles/*.json
var BenchmarksFS embed.FS

//go:embed models/catalog.json models/evidence/*.json
var ModelsFS embed.FS

//go:embed cli/schemas/*.schema.json
var SchemasFS embed.FS

//go:embed cli/src/inferyard/data/engine_fit/mlx_server.py
//go:embed cli/src/inferyard/data/local_engine/mlx_server.py
//go:embed cli/src/inferyard/data/methods.json
//go:embed cli/src/inferyard/data/metrics.json
//go:embed cli/src/inferyard/data/community/README.md
//go:embed cli/src/inferyard/data/community/configs/*.example.toml
//go:embed cli/src/inferyard/data/community/profile/*.json
var DataFS embed.FS

//go:embed studio/VERSION
var StudioVersionRaw string
