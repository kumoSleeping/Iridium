package desktop

// What ir start and ir server change: the settings the runtime follows (and the window shows),
// app.json.

// Fresh: no settings yet (ir has never been started or opened here).
func Fresh() bool { return !configExists() }

// SetServer turns this computer's own Iridium on (adding it if absent) or off.
func SetServer(on bool) error {
	_, err := setServer(on)
	return err
}

// Refresh the local address in place without switching away from the last remote.
func setServer(on bool) (Config, error) {
	var addr string
	if on {
		var err error
		addr, err = localAddress()
		if err != nil {
			return Config{}, err
		}
	}
	return updateConfig(func(c *Config) {
		c.NoServer = !on
		if on {
			c.setLocal(addr, c.current() == "")
		}
	})
}

// ServerOn: is this computer's own Iridium on in the settings?
func ServerOn() bool {
	c, _ := loadConfig()
	return c.serverOn()
}

// serverOn: this computer's own Iridium is in the list and not turned off.
func (c Config) serverOn() bool { return c.local() != nil && !c.NoServer }

// Needed: does anything here need the runtime (ir as a service): this computer's own Iridium on.
// Only showing others in the window needs none.
func Needed() bool {
	c, _ := loadConfig()
	return c.serverOn()
}

// RuntimeRecord is the running runtime's record; ok false: none runs.
func RuntimeRecord() (Record, bool) {
	for _, r := range Running() {
		if r.Kind == "runtime" {
			return r, true
		}
	}
	return Record{}, false
}
