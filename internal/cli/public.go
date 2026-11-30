package cli

import (
	"io"

	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/public"
)

// PublicOptions are the options of the daemon's public.Flow and public.Tunnel for the Iridium of
// the config file at cfgPath. out is not used (kept for its callers).
func PublicOptions(cfgPath string, _ io.Writer) (public.Options, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return public.Options{}, err
	}
	return publicOptions(cfg)
}
