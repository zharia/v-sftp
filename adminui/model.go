package adminui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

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

type model struct {
	listenAddr string
	healthAddr string
	backend    string
	dbType     string
	status     probeResult
	width      int
	height     int
	err        string
}

func Run() error {
	m := model{
		listenAddr: envOr("LISTEN_ADDR", "0.0.0.0:2022"),
		healthAddr: envOr("HEALTH_ADDR", "127.0.0.1:8081"),
		backend:    strings.ToLower(envOr("STORAGE_BACKEND", "filesystem")),
		dbType:     envOr("DB_TYPE", "sqlite"),
	}
	p := tea.NewProgram(m)
	_, err := p.Run()
	return err
}

func (m model) Init() tea.Cmd {
	return tea.Batch(probe(m.healthAddr), tick())
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		case "r":
			return m, probe(m.healthAddr)
		}
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case probeMsg:
		m.status = probeResult(msg)
		m.err = ""
	case errorMsg:
		m.err = string(msg)
	case tickMsg:
		return m, tea.Batch(probe(m.healthAddr), tick())
	}
	return m, nil
}

type errorMsg string

func (m model) View() tea.View {
	var b strings.Builder
	b.WriteString("v-sftp  /  ADMINISTRATION\n")
	b.WriteString(strings.Repeat("━", max(1, min(m.width, 72))) + "\n\n")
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
	if m.err != "" {
		b.WriteString("\n  Probe error       " + m.err + "\n")
	}
	b.WriteString("\n")
	b.WriteString("SECTIONS\n")
	b.WriteString("  [1] Overview     [2] Users (coming next)\n")
	b.WriteString("  [3] Connections (telemetry pending)\n")
	b.WriteString("  [4] Logs (coming next)  [5] Configuration\n")
	b.WriteString("\n")
	b.WriteString("r refresh  •  q quit\n")
	b.WriteString("Health is probed over HTTP; listener address is configuration, not a live socket check.\n")
	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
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
