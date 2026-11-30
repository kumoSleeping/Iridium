package desktop

import (
	"github.com/kumoSleeping/iridium/internal/config"
)

// 公网访问 (docs/public.md "桌面应用"): the globe of 此电脑 says whether this computer's Iridium is
// on the internet, and takes one to where that is turned on or off: its own page, 管理 › Iridium,
// 公网访问 unfolded. The app runs no steps of its own.

// publicOn: is this computer's Iridium on the internet?
func publicOn() bool {
	cfg, err := config.Load(localPath())
	return err == nil && cfg.Public.Origin != ""
}

// publicAddress is this computer's Iridium's public address; "": none.
func publicAddress() string {
	cfg, err := config.Load(localPath())
	if err != nil {
		return ""
	}
	return cfg.Public.Origin
}

// showPublic shows this computer's page at 公网访问, as pressing 此电脑 shows it, the rail's icon
// hidden or not; not running, it is started first (switchTo).
func (u *ui) showPublic() {
	c, _ := loadConfig()
	l := c.local()
	if l == nil {
		return
	}
	if st, _ := u.here.get(); st != localRunning {
		u.switchTo(l.URL)
		return
	}
	u.openIn(l.URL, l.URL+"/#/manage/public")
}
