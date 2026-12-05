package main

import (
	"errors"
	"reflect"
	"testing"

	"github.com/xilistudios/lele/pkg/config"
)

func TestRuntimeConfigReloadAppliesChannelsBeforeTheRegistrySwap(t *testing.T) {
	var applied []string

	reload := runtimeConfigReload{
		channels: func(*config.Config) error {
			applied = append(applied, "channels")
			return nil
		},
		agents: func(*config.Config) { applied = append(applied, "agents") },
		heartbeat: func(*config.Config) {
			applied = append(applied, "heartbeat")
		},
		devices: func(*config.Config) { applied = append(applied, "devices") },
	}

	if err := reload.apply(config.DefaultConfig()); err != nil {
		t.Fatalf("apply: %v", err)
	}

	want := []string{"channels", "agents", "heartbeat", "devices"}
	if !reflect.DeepEqual(applied, want) {
		t.Fatalf("steps applied in order %v, want %v", applied, want)
	}
}

func TestRuntimeConfigReloadFailingChannelsKeepTheRegistry(t *testing.T) {
	channelErr := errors.New("telegram token rejected")
	registrySwaps := 0
	applied := 0

	reload := runtimeConfigReload{
		channels: func(*config.Config) error { return channelErr },
		agents:   func(*config.Config) { registrySwaps++ },
		heartbeat: func(*config.Config) {
			applied++
		},
		devices: func(*config.Config) { applied++ },
	}

	err := reload.apply(config.DefaultConfig())
	if !errors.Is(err, channelErr) {
		t.Fatalf("apply error = %v, want the channel reload failure %v", err, channelErr)
	}
	if registrySwaps != 0 {
		t.Errorf("the agent registry was swapped %d times although the channel reload failed", registrySwaps)
	}
	if applied != 0 {
		t.Errorf("%d later steps ran although the channel reload failed", applied)
	}
}
