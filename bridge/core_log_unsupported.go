//go:build !linux

package bridge

import "context"

func (a *App) monitorCoreLog(context.Context) {}
