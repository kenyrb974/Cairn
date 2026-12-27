package store

// AccountRights is what the MongoDB account of the console may do.
type AccountRights struct {
	Open       bool     // MongoDB checks no password
	Clear      bool     // the connection leaves this machine unencrypted
	AppendOnly bool     // MongoDB itself keeps the audit log and the ledger from being changed
	Restore    bool     // it can replace the database by a backup
	Missing    []string // "update on users": something will fail
}
