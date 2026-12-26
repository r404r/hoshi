package webchat

import _ "embed"

//go:embed smart_turn_server.py
var smartTurnServerPy string

//go:embed haru_bridge.py
var haruBridgePy string

//go:embed favicon.svg
var faviconSVG []byte
