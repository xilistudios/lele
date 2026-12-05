package main

import "github.com/xilistudios/lele/pkg/config"

type runtimeConfigReload struct {
	channels  func(*config.Config) error
	agents    func(*config.Config)
	heartbeat func(*config.Config)
	devices   func(*config.Config)
}

func (r runtimeConfigReload) apply(updated *config.Config) error {
	if err := r.channels(updated); err != nil {
		return err
	}
	r.agents(updated)
	r.heartbeat(updated)
	r.devices(updated)
	return nil
}
