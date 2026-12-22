module hyttechat.com/hytte-bot/examples/commandbot

go 1.26.10

require hyttechat.com/hytte v1.3.0

require (
	github.com/coder/websocket v1.8.16 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

// Until hytte 1.3.0 is released, build against the checkout next to this
// repo (hytte-chat/hytte). Remove at release.
replace hyttechat.com/hytte => ../../../hytte
