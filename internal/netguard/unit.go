package netguard

import _ "embed"

// Users makes the accounts, with systemd-sysusers. Not DynamicUser: one
// could not read the file the other writes.
//
//go:embed cairn-netguard.conf
var Users string

// Unit, ReadUnit and SyncUnit are the systemd services.
//
//go:embed cairn-netguard.service
var Unit string

//go:embed cairn-netguard-sync.service
var SyncUnit string

//go:embed cairn-netguard-reader.service
var ReadUnit string
