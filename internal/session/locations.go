package session

import "encoding/json"

const locationsKey = "storage:locations"

// StorageLocations holds the local node's overrides. Empty paths use the defaults.
type StorageLocations struct {
	Scratch string `json:"scratch"`
	Cache   string `json:"cache"`
	GoCache string `json:"goCache"`
}

func (m *Manager) StorageLocations() StorageLocations {
	if p := m.locations.Load(); p != nil {
		return *p
	}
	return StorageLocations{}
}

// SetStorageLocations publishes only a successfully persisted change.
func (m *Manager) SetStorageLocations(v StorageLocations) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = m.o.Store.Keep(locationsKey, string(b)); err != nil {
		return err
	}
	m.locations.Store(&v)
	m.PublishGuilds()
	return nil
}
