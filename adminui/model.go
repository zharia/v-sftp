package adminui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"codelabs.co.zm/v-sftp/internal/admin"
	"codelabs.co.zm/v-sftp/internal/admincontrol"

	tea "charm.land/bubbletea/v2"
)

const refreshInterval = 5 * time.Second

type probeResult struct {
	liveness  string
	readiness string
	checkedAt time.Time
}

type probeMsg probeResult

type tickMsg time.Time

type telemetryMsg struct {
	snapshot admincontrol.Snapshot
	err      error
}

type UserService interface {
	ListUsers(context.Context) ([]admin.UserSummary, error)
	SetUserDisabled(context.Context, int, bool) error
	SetUserPermissions(context.Context, int, uint8) error
	CreatePublicKeyUser(context.Context, string, string, string, string, uint8) (int, error)
	CreatePasswordUser(context.Context, string, string, string, string, uint8) (int, error)
}

type usersMsg struct {
	users []admin.UserSummary
	err   error
}

type logsMsg struct { lines []string; err error }

type userActionMsg struct { username string; disabled bool; err error }
type userPermissionsMsg struct { username string; perms uint8; err error }
type createUserMsg struct { username string; id int; method string; err error }

type model struct {
	listenAddr string
	healthAddr string
	controlAddr       string
	activeConnections int
	connections []admincontrol.ConnectionSummary
	controlStatus     string
	backend    string
	dbType     string
	status     probeResult
	users      []admin.UserSummary
	usersErr   string
	logs       []string
	logsErr    string
	logFilter int
	selectedUser int
	confirmUserAction bool
	editingPermissions bool
	creatingUser bool
	newUserFields [5]string
	newUserPasswordMode bool
	newUserField int
	stagedPermissions uint8
	userActionStatus string
	userService UserService
	page       int
	width      int
}

func Run(users UserService) error {
	m := model{
		listenAddr:  envOr("LISTEN_ADDR", "0.0.0.0:2022"),
		healthAddr:  envOr("HEALTH_ADDR", "127.0.0.1:8081"),
		controlAddr: envOr("ADMIN_SOCKET_PATH", "./data/admin.sock"),
		backend:     strings.ToLower(envOr("STORAGE_BACKEND", "filesystem")),
		dbType:      envOr("DB_TYPE", "sqlite"),
		userService: users,
	}
	p := tea.NewProgram(m)
	_, err := p.Run()
	return err
}

func (m model) Init() tea.Cmd {
	return tea.Batch(probe(m.healthAddr), controlProbe(m.controlAddr), loadUsers(m.userService), tick())
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if m.page == 1 && m.creatingUser {
			key := msg.String()
			switch key {
			case "esc", "ctrl+c":
				m.creatingUser = false
				m.newUserFields = [5]string{}
			case "ctrl+t":
				m.newUserPasswordMode = !m.newUserPasswordMode
				m.newUserFields = [5]string{}
				m.newUserField = 3
			case "tab", "enter":
				fieldCount := 4
				if m.newUserPasswordMode { fieldCount = 5 }
				if m.newUserField < fieldCount-1 { m.newUserField++ } else { m.userActionStatus = "Use Ctrl+S to create the account" }
			case "ctrl+s":
				if m.newUserPasswordMode {
					cmd := createPasswordUser(m.userService, m.newUserFields)
					m.newUserFields = [5]string{}
					return m, cmd
				}
				cmd := createPublicKeyUser(m.userService, [4]string{m.newUserFields[0],m.newUserFields[1],m.newUserFields[2],m.newUserFields[3]})
				m.newUserFields = [5]string{}
				return m, cmd
			case "backspace":
				value := []rune(m.newUserFields[m.newUserField])
				if len(value) > 0 { m.newUserFields[m.newUserField] = string(value[:len(value)-1]) }
			default:
				if runes := []rune(key); len(runes) == 1 && !unicode.IsControl(runes[0]) {
					m.newUserFields[m.newUserField] += key
				}
			}
			return m, nil
		}
		if (m.page == 1 || m.page == 4) && m.editingPermissions {
			switch msg.String() {
			case "r": m.stagedPermissions ^= 1
			case "l": m.stagedPermissions ^= 2
			case "w": m.stagedPermissions ^= 4
			case "x": m.stagedPermissions ^= 8
			case "y":
				if m.selectedUser >= 0 && m.selectedUser < len(m.users) {
					user := m.users[m.selectedUser]
					m.editingPermissions = false
					m.userActionStatus = "Updating permissions…"
					return m, setUserPermissions(m.userService, user.ID, m.stagedPermissions, user.Username)
				}
			case "n", "esc":
				m.editingPermissions = false
			}
			return m, nil
		}
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.page == 4 {
				m.page = 1
				m.confirmUserAction = false
				m.editingPermissions = false
			} else {
				return m, tea.Quit
			}
		case "b":
			if m.page == 4 {
				m.page = 1
				m.confirmUserAction = false
				m.editingPermissions = false
			}
		case "enter":
			if m.page == 1 && !m.creatingUser && !m.confirmUserAction && !m.editingPermissions && m.selectedUser >= 0 && m.selectedUser < len(m.users) {
				m.page = 4
				m.userActionStatus = ""
			}
		case "up", "k":
			if m.page == 1 && m.selectedUser > 0 { m.selectedUser-- }
		case "down", "j":
			if m.page == 1 && m.selectedUser+1 < len(m.users) { m.selectedUser++ }
		case "d":
			if (m.page == 1 || m.page == 4) && len(m.users) > 0 && m.selectedUser >= 0 && m.selectedUser < len(m.users) && !m.editingPermissions { m.confirmUserAction = true; m.userActionStatus = "" }
		case "a":
			if m.page == 1 && !m.creatingUser {
				m.creatingUser = true
				m.newUserFields = [5]string{}
				m.newUserField = 0
				m.newUserPasswordMode = false
				m.confirmUserAction = false
				m.editingPermissions = false
				m.userActionStatus = ""
			}
		case "p":
			if (m.page == 1 || m.page == 4) && len(m.users) > 0 && m.selectedUser >= 0 && m.selectedUser < len(m.users) {
				m.confirmUserAction = false
				m.editingPermissions = true
				m.stagedPermissions = m.users[m.selectedUser].Perms
				m.userActionStatus = ""
			}
		case "n":
			m.confirmUserAction = false
			m.editingPermissions = false
		case "y":
			if (m.page == 1 || m.page == 4) && m.confirmUserAction && m.selectedUser >= 0 && m.selectedUser < len(m.users) {
				user := m.users[m.selectedUser]
				m.confirmUserAction = false
				m.userActionStatus = "Updating account status…"
				return m, setUserDisabled(m.userService, user.ID, !user.Disabled, user.Username)
			}
		case "1":
			m.page = 0
			m.creatingUser = false
			m.confirmUserAction = false
			m.editingPermissions = false
		case "2":
			m.page = 1
			m.creatingUser = false
			m.confirmUserAction = false
			m.editingPermissions = false
			return m, loadUsers(m.userService)
		case "3":
			m.page = 2
			m.creatingUser = false
			m.confirmUserAction = false
			m.editingPermissions = false
		case "4":
			m.page = 3
			m.creatingUser = false
			m.confirmUserAction = false
			m.editingPermissions = false
			return m, loadLogs(m.controlAddr)
		case "f":
			m.logFilter = (m.logFilter + 1) % 4
		case "r":
			m.creatingUser = false
			m.confirmUserAction = false
			m.editingPermissions = false
			return m, tea.Batch(probe(m.healthAddr), controlProbe(m.controlAddr), loadUsers(m.userService), loadLogs(m.controlAddr))
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case probeMsg:
		m.status = probeResult(msg)
	case telemetryMsg:
		if msg.err != nil { m.controlStatus = "unavailable" } else {
			m.activeConnections = msg.snapshot.ActiveConnections
			m.connections = msg.snapshot.Connections
			m.controlStatus = "connected"
		}
	case createUserMsg:
		m.creatingUser = false
		m.newUserFields = [5]string{}
		if msg.err != nil { m.userActionStatus = "Account creation failed; verify fields and inspect daemon logs" } else {
			m.userActionStatus = fmt.Sprintf("Created %s account %s (ID %d)", msg.method, safeCell(msg.username, 48), msg.id)
			return m, loadUsers(m.userService)
		}
	case userPermissionsMsg:
		if msg.err != nil { m.userActionStatus = "Permission update failed; inspect daemon logs" } else {
			m.userActionStatus = fmt.Sprintf("Updated permissions for %s to %s", safeCell(msg.username, 48), permissionLabel(msg.perms))
			return m, loadUsers(m.userService)
		}
	case userActionMsg:
		if msg.err != nil { m.userActionStatus = "Account update failed; inspect daemon logs" } else {
			if msg.disabled { m.userActionStatus = "Disabled account " + safeCell(msg.username, 48) } else { m.userActionStatus = "Enabled account " + safeCell(msg.username, 48) }
			return m, loadUsers(m.userService)
		}
	case logsMsg:
		m.logs = msg.lines
		m.logsErr = ""
		if msg.err != nil { m.logsErr = "log file unavailable; inspect daemon configuration" }
	case usersMsg:
		m.users = msg.users
		if m.selectedUser >= len(m.users) { m.selectedUser = max(0, len(m.users)-1) }
		m.usersErr = ""
		if msg.err != nil {
			m.usersErr = "check database connectivity and application logs"
		}
	case tickMsg:
		return m, tea.Batch(probe(m.healthAddr), controlProbe(m.controlAddr), loadLogs(m.controlAddr), tick())
	}
	return m, nil
}

func (m model) View() tea.View {
	var b strings.Builder
	b.WriteString("v-sftp  /  ADMINISTRATION\n")
	b.WriteString(strings.Repeat("━", max(1, min(m.width, 72))) + "\n\n")
	if m.page == 3 {
		b.WriteString("RECENT LOGS  (last 100 lines)\n")
		b.WriteString("  Filter: " + logFilterLabel(m.logFilter) + "  [f cycles all / error / warn / info]\n")
		if m.logsErr != "" {
			b.WriteString("  " + m.logsErr + "\n")
		} else if m.logs == nil {
			b.WriteString("  Loading logs…\n")
		} else {
			filtered := filterLogLines(m.logs, m.logFilter)
			if len(filtered) == 0 {
				b.WriteString("  No entries match this filter.\n")
			} else {
				for _, line := range filtered { b.WriteString("  " + safeCell(line, 240) + "\n") }
			}
		}
	} else if m.page == 2 {
		b.WriteString("ACTIVE CONNECTIONS\n")
		b.WriteString("  USERNAME             REMOTE ADDRESS                  CONNECTED SINCE\n")
		b.WriteString("  ───────────────────  ──────────────────────────────  ────────────────────\n")
		if m.controlStatus != "connected" {
			b.WriteString("  Local admin channel unavailable.\n")
		} else if len(m.connections) == 0 {
			b.WriteString("  No active SSH transports.\n")
		} else {
			for _, connection := range m.connections {
				username := connection.Username
				if username == "" {
					username = "(authenticating)"
				}
				b.WriteString(fmt.Sprintf("  %-19s  %-30s  %s\n", safeCell(username, 19), safeCell(connection.RemoteAddr, 30), connection.ConnectedAt.Local().Format("15:04:05")))
			}
		}
	} else if m.page == 4 {
			m.renderUserDetails(&b)
	} else if m.page == 1 {
		if m.creatingUser {
			labels := []string{"Username", "Display name", "Group name", "Public-key file"}
			b.WriteString("CREATE ACCOUNT\n")
			if m.newUserPasswordMode {
				labels = []string{"Username", "Display name", "Group name", "Password", "Confirm password"}
				b.WriteString("  Authentication: bcrypt password; minimum 12 characters; initial permissions: read + list\n")
			} else {
				b.WriteString("  Authentication: OpenSSH public key; initial permissions: read + list\n")
			}
			for index, label := range labels {
				marker := " "
				if index == m.newUserField { marker = ">" }
				value := safeCell(m.newUserFields[index], 80)
				if m.newUserPasswordMode && index >= 3 { value = maskedSecret(m.newUserFields[index]) }
				b.WriteString(fmt.Sprintf("  %s %-18s %s\n", marker, label+":", value))
			}
			b.WriteString("\n  Ctrl+T: switch authentication  •  Tab/Enter: next field  •  Ctrl+S: create  •  Esc: cancel\n")
			if m.userActionStatus != "" { b.WriteString("  " + m.userActionStatus + "\n") }
		} else {
			b.WriteString("USER ACCOUNTS\n")
			b.WriteString("  ID    USERNAME             DISPLAY NAME             GROUP          PERMISSIONS  STATE\n")
			b.WriteString("  ────  ───────────────────  ────────────────────────  ─────────────  ───────────  ────────\n")
			if m.usersErr != "" {
				b.WriteString("  Unable to load users: " + m.usersErr + "\n")
			} else if m.users == nil {
				b.WriteString("  Loading user inventory…\n")
			} else if len(m.users) == 0 {
				b.WriteString("  No user accounts found.\n")
			} else {
				for index, user := range m.users {
					state := "enabled"
					if user.Disabled { state = "disabled" }
					marker := " "
					if index == m.selectedUser { marker = ">" }
					b.WriteString(fmt.Sprintf("%s %-4d  %-19s  %-24s  %-13s  %-11s  %s\n",
						marker, user.ID, safeCell(user.Username, 19), safeCell(user.DisplayName, 24), safeCell(user.GroupName, 13), permissionLabel(user.Perms), state))
				}
				b.WriteString("\n  Enter: open selected account details\n")
				if m.editingPermissions && m.selectedUser < len(m.users) {
					b.WriteString(fmt.Sprintf("\n  Edit permissions for %q: %s\n", safeCell(m.users[m.selectedUser].Username, 48), permissionLabel(m.stagedPermissions)))
					b.WriteString("  r=read  l=list  w=write  x=delete; y=save, n=cancel\n")
				}
				if m.confirmUserAction && m.selectedUser < len(m.users) {
					user := m.users[m.selectedUser]
					action := "disable"
					if user.Disabled { action = "enable" }
					b.WriteString(fmt.Sprintf("\n  Confirm %s account %q?  y = confirm, n = cancel\n", action, safeCell(user.Username, 48)))
				}
			}
			if m.userActionStatus != "" { b.WriteString("  " + m.userActionStatus + "\n") }
		}
	} else {
		b.WriteString("OVERVIEW\n")
		b.WriteString(fmt.Sprintf("  SFTP listener     %s  (configured)\n", m.listenAddr))
		b.WriteString(fmt.Sprintf("  Storage backend   %s\n", m.backend))
		b.WriteString(fmt.Sprintf("  Database driver   %s\n", m.dbType))
		b.WriteString(fmt.Sprintf("  Health endpoint   http://%s\n\n", m.healthAddr))
		b.WriteString("SERVICE HEALTH\n")
		b.WriteString(fmt.Sprintf("  Liveness          %s\n", statusLabel(m.status.liveness)))
		b.WriteString(fmt.Sprintf("  Readiness         %s\n", statusLabel(m.status.readiness)))
		if !m.status.checkedAt.IsZero() {
			b.WriteString(fmt.Sprintf("  Last checked      %s\n", m.status.checkedAt.Local().Format("15:04:05")))
		} else {
			b.WriteString("  Last checked      awaiting first probe\n")
		}
		b.WriteString(fmt.Sprintf("  Active transports %d\n", m.activeConnections))
		b.WriteString(fmt.Sprintf("  Admin channel     %s\n\n", statusLabel(m.controlStatus)))
		b.WriteString("  Health is probed over HTTP; listener address is configuration, not a live socket check.\n")
	}
	b.WriteString("\n")
	if m.page == 4 {
		b.WriteString("b / Esc back to users  •  d enable/disable  •  p edit permissions  •  r refresh  •  q quit\n")
	} else {
		b.WriteString("1 overview  •  2 users  •  a add account  •  ↑/↓ select  •  Enter details  •  d disable/enable  •  p edit permissions  •  3 connections  •  4 logs  •  f filter logs  •  r refresh  •  q quit\n")
	}
	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
}

func (m model) renderUserDetails(b *strings.Builder) {
	b.WriteString("USER ACCOUNT DETAILS\n")
	if m.usersErr != "" {
		b.WriteString("  User inventory unavailable: " + m.usersErr + "\n")
		return
	}
	if m.selectedUser < 0 || m.selectedUser >= len(m.users) {
		b.WriteString("  No account is selected. Return to the user inventory and select an account.\n")
		return
	}
	user := m.users[m.selectedUser]
	state := "ENABLED"
	if user.Disabled { state = "DISABLED" }
	b.WriteString("\n")
	b.WriteString("  ACCOUNT IDENTITY\n")
	b.WriteString("  ──────────────────────────────────────────────────────────\n")
	b.WriteString(fmt.Sprintf("  Account ID       %d\n", user.ID))
	b.WriteString(fmt.Sprintf("  Username         %s\n", safeCell(user.Username, 96)))
	displayName := safeCell(user.DisplayName, 96)
	if displayName == "" { displayName = "(not set)" }
	b.WriteString(fmt.Sprintf("  Display name     %s\n", displayName))
	groupName := safeCell(user.GroupName, 96)
	if groupName == "" { groupName = "(not set)" }
	b.WriteString(fmt.Sprintf("  Group            %s\n", groupName))
	b.WriteString(fmt.Sprintf("  Account state    %s\n", state))
	authMethod := safeCell(user.AuthMethod, 48)
	if authMethod == "" { authMethod = "unknown" }
	b.WriteString(fmt.Sprintf("  Authentication   %s\n", authMethod))
	createdAt := safeCell(user.CreatedAt, 64)
	if createdAt == "" { createdAt = "(not recorded)" }
	b.WriteString(fmt.Sprintf("  Created at       %s\n", createdAt))
	b.WriteString("\n  FILESYSTEM PERMISSIONS\n")
	b.WriteString("  ──────────────────────────────────────────────────────────\n")
	permissions := []struct { bit uint8; name string; description string }{
		{1, "Read", "Read file contents"},
		{2, "List", "List directory contents"},
		{4, "Write", "Create and modify files"},
		{8, "Delete", "Delete files and directories"},
	}
	for _, permission := range permissions {
		granted := "DENIED"
		if user.Perms&permission.bit != 0 { granted = "GRANTED" }
		b.WriteString(fmt.Sprintf("  %-9s %-8s %s\n", permission.name, granted, permission.description))
	}
	b.WriteString(fmt.Sprintf("\n  Permission mask  %s (0x%02x)\n", permissionLabel(user.Perms), user.Perms))
	b.WriteString("\n  LIVE SESSIONS\n")
	b.WriteString("  ──────────────────────────────────────────────────────────\n")
	matches := 0
	for _, connection := range m.connections {
		if connection.Username != user.Username { continue }
		matches++
		connected := "unknown"
		if !connection.ConnectedAt.IsZero() { connected = connection.ConnectedAt.Local().Format("2006-01-02 15:04:05 MST") }
		b.WriteString(fmt.Sprintf("  Remote address   %s\n", safeCell(connection.RemoteAddr, 96)))
		b.WriteString(fmt.Sprintf("  Connected since  %s\n", connected))
	}
	if matches == 0 { b.WriteString("  No active SSH sessions for this account.\n") } else {
		b.WriteString(fmt.Sprintf("  Active sessions  %d\n", matches))
	}
	b.WriteString("\n  CREDENTIALS & HOST PATHS\n")
	b.WriteString("  ──────────────────────────────────────────────────────────\n")
	b.WriteString("  Password hashes, public keys and host filesystem paths are intentionally excluded from the management interface.\n")
	if m.confirmUserAction {
		action := "disable"
		if user.Disabled { action = "enable" }
		b.WriteString(fmt.Sprintf("\n  Confirm %s account %q?  y = confirm, n = cancel\n", action, safeCell(user.Username, 48)))
	}
	if m.editingPermissions {
		b.WriteString(fmt.Sprintf("\n  Edit permissions: %s\n", permissionLabel(m.stagedPermissions)))
		b.WriteString("  r=read  l=list  w=write  x=delete; y=save, n=cancel\n")
	}
	if m.userActionStatus != "" { b.WriteString("  " + m.userActionStatus + "\n") }
}

func loadUsers(service UserService) tea.Cmd {
	return func() tea.Msg {
		if service == nil {
			return usersMsg{err: fmt.Errorf("user service is unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		users, err := service.ListUsers(ctx)
		return usersMsg{users: users, err: err}
	}
}

func safeCell(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

func permissionLabel(perms uint8) string {
	var labels []string
	if perms&1 != 0 { labels = append(labels, "R") }
	if perms&2 != 0 { labels = append(labels, "L") }
	if perms&4 != 0 { labels = append(labels, "W") }
	if perms&8 != 0 { labels = append(labels, "D") }
	if len(labels) == 0 { return "none" }
	return strings.Join(labels, "")
}

func probe(addr string) tea.Cmd {
	return func() tea.Msg {
		client := &http.Client{Timeout: 2 * time.Second}
		result := probeResult{checkedAt: time.Now()}
		result.liveness = getHealth(client, "http://"+addr+"/livez")
		result.readiness = getHealth(client, "http://"+addr+"/readyz")
		return probeMsg(result)
	}
}

func getHealth(client *http.Client, endpoint string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "unknown"
	}
	resp, err := client.Do(req)
	if err != nil {
		return "unreachable"
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return "healthy"
	case http.StatusServiceUnavailable:
		return "not ready"
	default:
		return fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
}

func tick() tea.Cmd {
	return tea.Tick(refreshInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func statusLabel(status string) string {
	if status == "" {
		return "checking…"
	}
	return status
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func controlProbe(path string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		snapshot, err := admincontrol.Fetch(ctx, path)
		return telemetryMsg{snapshot: snapshot, err: err}
	}
}

func loadLogs(path string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		lines, err := admincontrol.FetchLogs(ctx, path, 100)
		return logsMsg{lines: lines, err: err}
	}
}

func logFilterLabel(filter int) string {
	switch filter {
	case 1: return "ERROR"
	case 2: return "WARN"
	case 3: return "INFO"
	default: return "ALL"
	}
}

func filterLogLines(lines []string, filter int) []string {
	if filter == 0 { return lines }
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		upper := strings.ToUpper(line)
		switch filter {
		case 1:
			if strings.Contains(upper, "ERROR") || strings.Contains(upper, "FATAL") || strings.Contains(upper, "DPANIC") { result = append(result, line) }
		case 2:
			if strings.Contains(upper, "WARN") { result = append(result, line) }
		case 3:
			if strings.Contains(upper, "INFO") { result = append(result, line) }
		}
	}
	return result
}

func setUserDisabled(service UserService, id int, disabled bool, username string) tea.Cmd {
	return func() tea.Msg {
		if service == nil { return userActionMsg{username: username, disabled: disabled, err: fmt.Errorf("user service unavailable")} }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := service.SetUserDisabled(ctx, id, disabled)
		return userActionMsg{username: username, disabled: disabled, err: err}
	}
}

func setUserPermissions(service UserService, id int, perms uint8, username string) tea.Cmd {
	return func() tea.Msg {
		if service == nil { return userPermissionsMsg{username: username, perms: perms, err: fmt.Errorf("user service unavailable")} }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := service.SetUserPermissions(ctx, id, perms)
		return userPermissionsMsg{username: username, perms: perms, err: err}
	}
}

func createPublicKeyUser(service UserService, fields [4]string) tea.Cmd {
	return func() tea.Msg {
		if service == nil { return createUserMsg{username: fields[0], err: fmt.Errorf("user service unavailable")} }
		keyPath := strings.TrimSpace(fields[3])
		info, err := os.Stat(keyPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 16*1024 {
			return createUserMsg{username: fields[0], err: fmt.Errorf("public-key file must be a regular file no larger than 16 KiB")}
		}
		file, err := os.Open(keyPath)
		if err != nil { return createUserMsg{username: fields[0], err: err} }
		keyBytes, readErr := io.ReadAll(io.LimitReader(file, 16*1024+1))
		closeErr := file.Close()
		if readErr != nil { return createUserMsg{username: fields[0], err: readErr} }
		if closeErr != nil { return createUserMsg{username: fields[0], err: closeErr} }
		if len(keyBytes) == 0 || len(keyBytes) > 16*1024 {
			return createUserMsg{username: fields[0], err: fmt.Errorf("public-key file must contain 1-16 KiB")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		id, err := service.CreatePublicKeyUser(ctx, fields[0], fields[1], fields[2], string(keyBytes), 3)
		return createUserMsg{username: fields[0], id: id, method: "public-key", err: err}
	}
}


// maskedSecret returns a fixed-width-independent visual mask. It never returns
// any portion of the supplied credential.
func maskedSecret(secret string) string {
	if secret == "" {
		return ""
	}
	return strings.Repeat("•", min(len([]rune(secret)), 24))
}

func createPasswordUser(service UserService, fields [5]string) tea.Cmd {
	return func() tea.Msg {
		username := strings.TrimSpace(fields[0])
		if fields[3] == "" || fields[3] != fields[4] {
			return createUserMsg{username: username, err: fmt.Errorf("passwords are required and must match")}
		}
		if len(fields[3]) < 12 || len(fields[3]) > 72 {
			return createUserMsg{username: username, err: fmt.Errorf("password must contain between 12 and 72 bytes")}
		}
		if service == nil {
			return createUserMsg{username: username, err: fmt.Errorf("user service unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		id, err := service.CreatePasswordUser(ctx, fields[0], fields[1], fields[2], fields[3], 3)
		return createUserMsg{username: username, id: id, method: "password", err: err}
	}
}


