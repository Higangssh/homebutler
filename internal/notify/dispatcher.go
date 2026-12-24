package notify

import (
	"sync"
	"time"
)

type Dispatcher struct {
	Providers *ProviderConfig
	Cooldown  time.Duration
	cooldowns map[string]time.Time
	mu        sync.Mutex
	sendFunc  func(*ProviderConfig, Event) []error
}

func (d *Dispatcher) SetSendFunc(fn func(*ProviderConfig, Event) []error) {
	if fn != nil {
		d.sendFunc = fn
	}
}

func NewDispatcher(providers *ProviderConfig, cooldown time.Duration) *Dispatcher {
	return &Dispatcher{
		Providers: providers,
		Cooldown:  cooldown,
		cooldowns: make(map[string]time.Time),
		sendFunc:  SendAll,
	}
}

func (d *Dispatcher) Send(key string, event Event, now time.Time) []error {
	providers := d.resolveProviders(event)
	if providers == nil || providers.IsEmpty() {
		return nil
	}

	if key == "" {
		key = event.Fingerprint
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if key != "" && d.Cooldown > 0 {
		if last, ok := d.cooldowns[key]; ok && now.Before(last.Add(d.Cooldown)) {
			return nil
		}
	}

	errs := d.sendFunc(providers, event)
	if key != "" {
		d.cooldowns[key] = now
	}
	return errs
}

// Due reports whether key is outside its cooldown, and starts the cooldown
// when it is. It is Send's cooldown on its own, for a caller that delivers
// the event somewhere besides the providers and wants one decision for both.
func (d *Dispatcher) Due(key string, now time.Time) bool {
	if key == "" || d.Cooldown <= 0 {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if last, ok := d.cooldowns[key]; ok && now.Before(last.Add(d.Cooldown)) {
		return false
	}
	d.cooldowns[key] = now
	return true
}

func (d *Dispatcher) SendImmediate(event Event) []error {
	providers := d.resolveProviders(event)
	if providers == nil || providers.IsEmpty() {
		return nil
	}
	return d.sendFunc(providers, event)
}

func (d *Dispatcher) resolveProviders(event Event) *ProviderConfig {
	if d.Providers == nil {
		return nil
	}
	if len(event.Channels) == 0 {
		return d.Providers
	}

	filtered := &ProviderConfig{host: d.Providers.host}
	for _, ch := range event.Channels {
		for _, p := range providers {
			if p.channel == ch {
				p.pick(filtered, d.Providers)
			}
		}
	}
	if filtered.IsEmpty() {
		return nil
	}
	return filtered
}
