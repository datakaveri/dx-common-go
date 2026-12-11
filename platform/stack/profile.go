package stack

import (
	"fmt"
	"maps"
	"slices"
)

// Profile is a named set of drivers and the defaults for which ones run.
//
// It is a value: every method returns a changed copy and leaves the receiver
// alone, so a built-in profile can be extended freely:
//
//	p3dx := profile.Plain().
//		Named("p3dx").
//		Enable(stack.Storage, "minio").
//		Enable(stack.Identity, "oidc").
//		With(myDriver)
type Profile struct {
	name    string
	summary string
	drivers map[Kind]map[string]Driver
	enabled map[Kind]choice
}

type choice struct {
	driver   string
	optional bool
}

// NewProfile returns an empty profile: no drivers, nothing enabled.
func NewProfile(name, summary string) Profile {
	return Profile{
		name: name, summary: summary,
		drivers: map[Kind]map[string]Driver{},
		enabled: map[Kind]choice{},
	}
}

// IsZero reports whether p is the zero Profile: no name and no drivers.
func (p Profile) IsZero() bool { return p.name == "" && len(p.drivers) == 0 }

// Name is the profile's name.
func (p Profile) Name() string { return p.name }

// Summary is the profile's one-line description.
func (p Profile) Summary() string { return p.summary }

// Named returns a copy under a new name: the start of a custom profile built
// on this one.
func (p Profile) Named(name string) Profile {
	c := p.clone()
	c.name = name
	return c
}

// Describe returns a copy with a new one-line description.
func (p Profile) Describe(summary string) Profile {
	c := p.clone()
	c.summary = summary
	return c
}

// With returns a copy that also offers drivers. A driver with the same kind
// and name as an existing one replaces it.
func (p Profile) With(drivers ...Driver) Profile {
	c := p.clone()
	for _, d := range drivers {
		if d.Kind == "" || d.Name == "" || d.Open == nil {
			panic(fmt.Sprintf("stack: driver %q/%q needs Kind, Name and Open", d.Kind, d.Name))
		}
		if isOff(d.Name) {
			panic(fmt.Sprintf("stack: %q cannot be a driver name; it means off", d.Name))
		}
		if c.drivers[d.Kind] == nil {
			c.drivers[d.Kind] = map[string]Driver{}
		}
		c.drivers[d.Kind][d.Name] = d
	}
	return c
}

// Enable returns a copy that runs kind with the named driver by default.
// The driver must be one the profile offers.
func (p Profile) Enable(k Kind, driver string) Profile {
	if _, ok := p.drivers[k][driver]; !ok {
		panic(fmt.Sprintf("stack: profile %q has no %s driver %q (have %v)", p.name, k, driver, p.DriverNames(k)))
	}
	c := p.clone()
	c.enabled[k] = choice{driver: driver}
	return c
}

// Optional returns a copy in which kind, when it runs, may fail to start
// without stopping the boot: the application then gets a nil handle and must
// cope. Use it only where a real degraded mode exists.
func (p Profile) Optional(k Kind) Profile {
	c := p.clone()
	ch := c.enabled[k]
	ch.optional = true
	c.enabled[k] = ch
	return c
}

// Disable returns a copy in which kind is off by default.
func (p Profile) Disable(k Kind) Profile {
	c := p.clone()
	delete(c.enabled, k)
	return c
}

// Default is the driver that runs for kind unless config says otherwise, or
// "" when the kind is off by default.
func (p Profile) Default(k Kind) string { return p.enabled[k].driver }

// DriverNames lists the drivers the profile offers for kind, sorted.
func (p Profile) DriverNames(k Kind) []string { return sortedKeys(p.drivers[k]) }

// Driver returns the named driver for kind.
func (p Profile) Driver(k Kind, name string) (Driver, bool) {
	d, ok := p.drivers[k][name]
	return d, ok
}

// KindsOffered lists every kind the profile has drivers for: the built-in
// kinds first, in their usual order, then any custom kinds, sorted.
func (p Profile) KindsOffered() []Kind {
	var out []Kind
	for _, k := range Kinds {
		if len(p.drivers[k]) > 0 {
			out = append(out, k)
		}
	}
	var custom []Kind
	for k := range p.drivers {
		if !slices.Contains(Kinds, k) {
			custom = append(custom, k)
		}
	}
	slices.Sort(custom)
	return append(out, custom...)
}

func (p Profile) clone() Profile {
	c := Profile{name: p.name, summary: p.summary,
		drivers: make(map[Kind]map[string]Driver, len(p.drivers)),
		enabled: maps.Clone(p.enabled)}
	if c.enabled == nil {
		c.enabled = map[Kind]choice{}
	}
	for k, m := range p.drivers {
		c.drivers[k] = maps.Clone(m)
	}
	return c
}
