package admin

// UserSummary is the credential-free projection exposed to administrative
// interfaces. It intentionally omits password hashes, public keys, and
// host filesystem paths.
type UserSummary struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	GroupName   string `json:"group_name"`
	Perms       uint8  `json:"permissions"`
	Disabled    bool   `json:"disabled"`
	AuthMethod  string `json:"auth_method"`
	CreatedAt   string `json:"created_at"`
}
