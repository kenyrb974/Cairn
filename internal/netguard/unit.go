package netguard

import _ "embed"

// Unit and ReadUnit are the two systemd services.
//
//go:embed cairn-netguard.service
var Unit string

//go:embed cairn-netguard-reader.service
var ReadUnit string
