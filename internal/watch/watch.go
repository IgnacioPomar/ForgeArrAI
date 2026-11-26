// Package watch is the terminal viewer of a runner worker: agent and tool
// output in two independent panels plus a status bar. It only observes;
// closing it never stops the worker.
package watch

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"dor/internal/runner"
)

const maxLines = 5000

type (
	eventMsg     runner.Event
	connectedMsg struct{}
	droppedMsg   struct{ err error }
)

type panel struct {
	title   string
	lines   []string // raw lines
	wrapped []string // lines wrapped to the panel width
	view    viewport.Model
	follow  bool // stick to the bottom while new lines arrive
	dirty   bool
}

func (p *panel) add(line string) {
	p.lines = append(p.lines, line)
	p.wrapped = append(p.wrapped, wrap(line, p.view.Width))
	if len(p.lines) > maxLines {
		p.lines = p.lines[len(p.lines)-maxLines:]
		p.wrapped = p.wrapped[len(p.wrapped)-maxLines:]
	}
	p.dirty = true
}

func (p *panel) rewrap() {
	p.wrapped = p.wrapped[:0]
	for _, line := range p.lines {
		p.wrapped = append(p.wrapped, wrap(line, p.view.Width))
	}
	p.dirty = true
}

func (p *panel) refresh() {
	if !p.dirty {
		return
	}
	p.dirty = false
	p.view.SetContent(strings.Join(p.wrapped, "\n"))
	if p.follow {
		p.view.GotoBottom()
	}
}

func wrap(line string, width int) string {
	line = strings.ReplaceAll(line, "\t", "    ")
	if width <= 0 || lipgloss.Width(line) <= width {
		return line
	}
	return lipgloss.NewStyle().Width(width).Render(line)
}

type tickMsg struct{}

func tick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

type model struct {
	events    chan tea.Msg
	agent     panel
	tools     panel
	focus     int // 0 agent, 1 tools
	status    runner.Status
	connected bool
	lastErr   string
	width     int
	height    int
}

var (
	borderActive   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("12"))
	borderInactive = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8"))
	titleStyle     = lipgloss.NewStyle().Bold(true)
	statusStyle    = lipgloss.NewStyle().Reverse(true).Padding(0, 1)
)

func (m *model) Init() tea.Cmd { return tea.Batch(m.next(), tick()) }

func (m *model) next() tea.Cmd {
	return func() tea.Msg { return <-m.events }
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "tab":
			m.focus = 1 - m.focus
			return m, nil
		case "end", "G":
			p := m.focused()
			p.follow = true
			p.view.GotoBottom()
			return m, nil
		}
		p := m.focused()
		var cmd tea.Cmd
		p.view, cmd = p.view.Update(msg)
		p.follow = p.view.AtBottom()
		return m, cmd
	case tea.MouseMsg:
		p := &m.agent
		if msg.X >= m.width/2 {
			p = &m.tools
		}
		var cmd tea.Cmd
		p.view, cmd = p.view.Update(msg)
		p.follow = p.view.AtBottom()
		return m, cmd
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		return m, nil
	case tickMsg:
		m.agent.refresh()
		m.tools.refresh()
		return m, tick()
	case connectedMsg:
		// A reconnect replays the worker buffer: start from scratch.
		m.connected, m.lastErr = true, ""
		m.agent.lines, m.agent.wrapped = nil, nil
		m.tools.lines, m.tools.wrapped = nil, nil
		m.agent.dirty, m.tools.dirty = true, true
		return m, m.next()
	case droppedMsg:
		m.connected = false
		if msg.err != nil {
			m.lastErr = msg.err.Error()
		}
		return m, m.next()
	case eventMsg:
		if msg.Status != nil {
			m.status = *msg.Status
		}
		switch msg.Panel {
		case runner.PanelAgent:
			m.agent.add(msg.Line)
		case runner.PanelTools:
			m.tools.add(msg.Line)
		}
		return m, m.next()
	}
	return m, nil
}

func (m *model) focused() *panel {
	if m.focus == 0 {
		return &m.agent
	}
	return &m.tools
}

func (m *model) layout() {
	half := m.width / 2
	h := max(m.height-2-2-1, 3) // borders, title, status bar
	m.agent.view.Width, m.agent.view.Height = max(half-2, 10), h
	m.tools.view.Width, m.tools.view.Height = max(m.width-half-2, 10), h
	m.agent.rewrap()
	m.tools.rewrap()
	m.agent.refresh()
	m.tools.refresh()
}

func (m *model) View() string {
	if m.width == 0 {
		return "conectando…"
	}
	render := func(p *panel, active bool, state string) string {
		style := borderInactive
		if active {
			style = borderActive
		}
		title := titleStyle.Render(p.title)
		if state != "" {
			title += " · " + state
		}
		if !p.follow {
			title += " · (pausado, End para seguir)"
		}
		title = lipgloss.NewStyle().MaxWidth(p.view.Width).Render(title)
		return style.Render(lipgloss.JoinVertical(lipgloss.Left, title, p.view.View()))
	}
	panes := lipgloss.JoinHorizontal(lipgloss.Top,
		render(&m.agent, m.focus == 0, m.status.AgentState),
		render(&m.tools, m.focus == 1, m.status.ToolState))
	return lipgloss.JoinVertical(lipgloss.Left, panes, m.statusBar())
}

func (m *model) statusBar() string {
	s := m.status
	conn := "conectado"
	if !m.connected {
		conn = "desconectado — reintentando"
		if m.lastErr != "" {
			conn += " (" + m.lastErr + ")"
		}
	}
	session := s.SessionID
	if len(session) > 8 {
		session = session[:8]
	}
	text := fmt.Sprintf("Tarea %s · Sesión %s · Paso %s · %s · Correcciones %d/%d · %s · Tab cambia panel · q sale",
		orDash(s.ExecutionID), orDash(session), orDash(s.StepID), s.State, s.Round, s.MaxCorrections, conn)
	return statusStyle.Width(m.width).MaxWidth(m.width).Render(text)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Run starts the viewer on socketPath and reconnects until the user quits.
func Run(ctx context.Context, socketPath string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := &model{
		events: make(chan tea.Msg, 1024),
		agent:  panel{title: "Agente", follow: true, view: viewport.New(10, 3)},
		tools:  panel{title: "Herramientas", follow: true, view: viewport.New(10, 3)},
		status: runner.Status{State: "sin datos"},
	}
	go connectLoop(ctx, socketPath, m.events)
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx)).Run()
	return err
}

func connectLoop(ctx context.Context, socketPath string, out chan<- tea.Msg) {
	send := func(msg tea.Msg) bool {
		select {
		case out <- msg:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for ctx.Err() == nil {
		var d net.Dialer
		conn, err := d.DialContext(ctx, "unix", socketPath)
		if err != nil {
			if !send(droppedMsg{err}) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if !send(connectedMsg{}) {
			conn.Close()
			return
		}
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			var ev runner.Event
			if json.Unmarshal(scanner.Bytes(), &ev) != nil {
				continue
			}
			if !send(eventMsg(ev)) {
				conn.Close()
				return
			}
		}
		conn.Close()
		if !send(droppedMsg{scanner.Err()}) {
			return
		}
	}
}
