package addon

import (
	"fmt"
	"sync"
)

type AddonRegistry interface {
	Register(addon Addon)
	Get(name string) Addon
	List() []Addon
}

type defaultRegistry struct {
	registry map[string]Addon
	lock     sync.RWMutex
}

var (
	globalRegistry = &defaultRegistry{
		registry: make(map[string]Addon),
	}
)

func Register(addon Addon) {
	globalRegistry.Register(addon)
}

func Get(name string) Addon {
	return globalRegistry.Get(name)
}

func List() []Addon {
	return globalRegistry.List()
}

func GetRegistry() AddonRegistry {
	return globalRegistry
}

func NewRegistry() AddonRegistry {
	return &defaultRegistry{
		registry: make(map[string]Addon),
	}
}

func (r *defaultRegistry) Register(addon Addon) {
	r.lock.Lock()
	defer r.lock.Unlock()

	if _, exists := r.registry[addon.Name()]; exists {
		panic(fmt.Sprintf("Addon %s already registered", addon.Name()))
	}

	r.registry[addon.Name()] = addon
}

func (r *defaultRegistry) Get(name string) Addon {
	r.lock.RLock()
	defer r.lock.RUnlock()

	return r.registry[name]
}

func (r *defaultRegistry) List() []Addon {
	r.lock.RLock()
	defer r.lock.RUnlock()

	addons := make([]Addon, 0, len(r.registry))
	for _, addon := range r.registry {
		addons = append(addons, addon)
	}

	return addons
}
