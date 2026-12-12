package desktop

import (
	"os"
	"path/filepath"
	"testing"

)

func TestBuildTrayPanelAndFlyoutOpts(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"public":{"origin":"https://ir.example.com"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IRIDIUM_CONFIG", cfgPath)

	trayTodo.Lock()
	wasN := trayTodo.n
	trayTodo.n = 3
	trayTodo.Unlock()
	t.Cleanup(func() {
		trayTodo.Lock()
		trayTodo.n = wasN
		trayTodo.Unlock()
	})

	sideFeed.Lock()
	sideInit()
	sideFeed.sides["https://b.example"] = sideAt{Up: true}
	sideFeed.Unlock()
	t.Cleanup(func() {
		sideFeed.Lock()
		delete(sideFeed.sides, "https://b.example")
		sideFeed.Unlock()
	})

	c := Config{
		Theme:   "light",
		Current: "https://b.example",
		Servers: []Server{
			{URL: "http://127.0.0.1:7810", Local: true},
			{URL: "https://b.example", Title: "Beta", LoggedIn: true},
			{URL: "https://c.example", Title: "Gamma", LoggedIn: false},
		},
	}
	u := &ui{
		lamps: map[string]railLamps{
			"https://b.example": {Running: true, Asks: 2, Unread: true},
		},
	}
	st := u.buildTrayPanel(c)
	if !st.localOn || st.publicURL != "https://ir.example.com" || st.todo != 3 {
		t.Fatalf("header/todo state: localOn=%v pub=%q todo=%d", st.localOn, st.publicURL, st.todo)
	}
	if len(st.servers) != 3 {
		t.Fatalf("servers count: %d", len(st.servers))
	}
	if !st.servers[0].local || st.servers[1].url != "https://b.example" || !st.servers[1].active || !st.servers[1].running || st.servers[1].asks != 2 || st.servers[2].loggedIn {
		t.Fatalf("server rows: %+v", st.servers)
	}


	c.NoServer = true
	stopped := u.buildTrayPanel(c)
	if stopped.localOn || stopped.publicURL != "" || stopped.localStatus != "已停止" {
		t.Fatalf("stopped local state: localOn=%v pub=%q status=%q", stopped.localOn, stopped.publicURL, stopped.localStatus)
	}

	opts := trayFlyoutOpts(nil, nil)
	if opts.MinWidth != 320 || opts.MaxWidth != 320 || !opts.FitContent || opts.CornerRadius != 12 {
		t.Fatalf("flyout opts: %+v", opts)
	}
}
