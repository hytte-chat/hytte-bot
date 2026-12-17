module hyttechat.com/hytte-bot

go 1.26.10

require hyttechat.com/hytte v0.0.0-00010101000000-000000000000

require (
	github.com/coder/websocket v1.8.16 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	gopkg.in/yaml.v3 v3.0.1
)

// Until hytte publishes a release with pkg/client and pkg/e2e, build against
// the sibling checkout. Swap for a tagged version before releasing.
replace hyttechat.com/hytte => ../hytte
