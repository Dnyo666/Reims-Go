package guest

import (
	"strings"

	"github.com/Nwflower/reims-go/internal/plugin"
	"github.com/Nwflower/reims-go/internal/plugin/builtin"
	"github.com/Nwflower/reims-go/internal/version"
)

// Register adds the optional built-in macOS guest plugin to reg.
func Register(reg *plugin.Registry, cb builtin.HostCallbacks, desiredFn func(string, bool) bool) error {
	if desiredFn == nil {
		desiredFn = func(_ string, def bool) bool { return def }
	}
	ver := strings.TrimPrefix(strings.TrimSpace(version.Version), "v")
	return reg.Register(Definition(ver, cb, desiredFn(ID, true)))
}
