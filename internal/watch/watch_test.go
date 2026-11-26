package watch

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"

	"dor/internal/runner"
)

func newModel() *model {
	return &model{
		events: make(chan tea.Msg, 1),
		agent:  panel{title: "Agente", follow: true, view: viewport.New(10, 3)},
		tools:  panel{title: "Herramientas", follow: true, view: viewport.New(10, 3)},
	}
}

func TestViewShowsPanelsAndStatus(t *testing.T) {
	m := newModel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m.Update(connectedMsg{})
	m.Update(eventMsg(runner.Event{Panel: runner.PanelAgent, Line: "▶ Edit textutil.go"}))
	m.Update(eventMsg(runner.Event{Panel: runner.PanelTools, Line: "--- FAIL: TestReverse"}))
	m.Update(eventMsg(runner.Event{Status: &runner.Status{ExecutionID: "T-1", SessionID: "abcdef123456", StepID: "tests", State: "ejecutando herramienta", Round: 1, MaxCorrections: 3}}))
	m.Update(tickMsg{})

	view := m.View()
	assert.Contains(t, view, "Agente")
	assert.Contains(t, view, "Herramientas")
	assert.Contains(t, view, "▶ Edit textutil.go")
	assert.Contains(t, view, "--- FAIL: TestReverse")
	assert.Contains(t, view, "Tarea T-1")
	assert.Contains(t, view, "Correcciones 1/3")
	assert.Contains(t, view, "abcdef12")
}

func TestReconnectReplacesBuffer(t *testing.T) {
	m := newModel()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.Update(eventMsg(runner.Event{Panel: runner.PanelAgent, Line: "old"}))
	m.Update(connectedMsg{})
	m.Update(eventMsg(runner.Event{Panel: runner.PanelAgent, Line: "replayed"}))
	m.Update(tickMsg{})
	assert.Equal(t, []string{"replayed"}, m.agent.lines)
	assert.False(t, strings.Contains(m.View(), "old"))
}

func TestScrollUpPausesFollow(t *testing.T) {
	m := newModel()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	for range 50 {
		m.Update(eventMsg(runner.Event{Panel: runner.PanelAgent, Line: "line"}))
	}
	m.Update(tickMsg{})
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	assert.False(t, m.agent.follow)
	m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	assert.True(t, m.agent.follow)
}
