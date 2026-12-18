package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

// The desktop starts Link's server before restoring windows, including for older
// installations that never opened this computer or had stopped it.
func TestDesktopServerUpgrade(t *testing.T) {
	const remote = "https://remote.example"
	for _, tt := range []struct {
		name, old string
	}{
		{"fresh", ""},
		{"remote only", `{"servers":[{"url":"https://remote.example","loggedIn":true}],"current":"https://remote.example"}`},
		{"stopped", `{"noServer":true,"hideLocal":true,"servers":[{"local":true,"url":"http://localhost:1234"},{"url":"https://remote.example","loggedIn":true}],"current":"https://remote.example"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "app.json")
			t.Setenv("IR_APP_CONFIG", path)
			t.Setenv("IRIDIUM_CONFIG", filepath.Join(dir, "config.json"))
			if tt.old != "" {
				if err := os.WriteFile(path, []byte(tt.old), 0600); err != nil {
					t.Fatal(err)
				}
			}
			addr, err := localAddress()
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				c, err := setServer(true)
				if err != nil || !c.serverOn() || c.local().URL != addr {
					t.Fatalf("startup: %+v, %v", c, err)
				}
				if tt.old == "" {
					if len(c.Servers) != 1 || c.current() != addr {
						t.Fatalf("fresh: %+v", c)
					}
				} else if len(c.Servers) != 2 || c.current() != remote || !c.server(remote).LoggedIn || c.HideLocal != (tt.name == "stopped") {
					t.Fatalf("changed the previous window: %+v", c)
				}
			}
			(&ui{}).keepWindows() // the last window closed
			if !ServerOn() || !Needed() {
				t.Fatal("closing the last window must leave the local server running")
			}
			if _, err := setServer(false); err != nil || Needed() {
				t.Fatalf("server off: %v", err)
			}
		})
	}
}

func TestSettings(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	t.Setenv("IRIDIUM_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	// Nothing runs till asked for: no Iridium of its own.
	if !Fresh() || ServerOn() || Needed() {
		t.Fatal("fresh settings: something on")
	}
	if err := SetServer(true); err != nil || !ServerOn() || !Needed() {
		t.Fatalf("server on: %v", err)
	}
	if c, _ := loadConfig(); c.local() == nil || c.current() != c.local().URL {
		t.Fatalf("server on: not in the list, shown: %+v", c)
	}
	SetServer(false)
	if ServerOn() || Needed() {
		t.Fatal("server off: still needed")
	}
}
