//go:build !js

package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
)

var updaterEnabled bool

func initUpdater() {
	mygo.Use(updater.Plugin)
	updaterEnabled = true
}

func updaterMenuItem() *mygo.MenuItem {
	// Skip in tests where main() never initialized the plugin or event loop.
	if !updaterEnabled {
		return nil
	}
	return updater.MenuItem()
}
