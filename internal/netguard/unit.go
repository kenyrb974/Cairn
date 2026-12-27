package netguard

import _ "embed"

// Users makes the two accounts, with systemd-sysusers. Not DynamicUser: one
// could not read the file the other writes.
//
//go:embed cairn-netguard.conf
var Users string

// Unit and ReadUnit are the two systemd services.
//
//go:embed cairn-netguard.service
var Unit string

//go:embed cairn-netguard-reader.service
var ReadUnit string
