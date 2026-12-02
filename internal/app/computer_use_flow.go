package app

import (
	"errors"

	"github.com/Nwflower/reims-go/internal/console"
	"github.com/Nwflower/reims-go/internal/plugin/builtin"
)

var fallbackComputerUse = console.NewManager()

func (a *App) computerUseService() (builtin.ComputerUseService, error) {
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil {
		return fallbackComputerUse, nil
	}
	raw, ok := mgr.Registry().LookupService(builtin.ServiceComputerUse)
	if !ok {
		return nil, errors.New("virtual machine interaction is disabled")
	}
	service, ok := raw.(builtin.ComputerUseService)
	if !ok || service == nil {
		return nil, errors.New("virtual machine interaction service is unavailable")
	}
	return service, nil
}
