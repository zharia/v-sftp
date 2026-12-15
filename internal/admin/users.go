package admin

// UserSummary is the credential-free projection exposed to administrative
// interfaces. It intentionally omits password hashes, public keys, and
// host filesystem paths.
type UserSummary struct {
	ID          int
	Username    string
	DisplayName string
	GroupName   string
	Perms       uint8
	Disabled    bool
}
