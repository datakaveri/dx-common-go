package stack

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// Component is one kind the plan runs, with its driver.
type Component struct {
	Kind   Kind
	Driver Driver
	// Optional components may fail to start; the application then gets nil.
	Optional bool
	// From says who chose the driver: "profile" (its default) or "config".
	From string
}

// Name is "kind: driver", used in log lines and the listing.
func (c Component) Name() string { return string(c.Kind) + ": " + c.Driver.Name }

// Plan is a resolved stack: which components run, and in which order.
type Plan struct {
	Profile Profile
	// Components in start order. Components in the same Level start
	// together.
	Components []Component
	// Levels groups Components by start wave: every component in level n
	// needs only components in levels before n.
	Levels [][]Component
	// Off lists the kinds the profile offers that are not running.
	Off []Kind
}

// Resolve combines the profile's defaults with the `stack:` block of the
// configuration and orders the result.
//
// The block maps a kind to a driver name, or to a block for the longer form:
//
//	stack:
//	  cache: redis
//	  events:
//	    use: rabbitmq
//	    optional: true
//
// Every mistake is reported at once, with the choices that would work.
func Resolve(p Profile, src Source) (*Plan, error) {
	var errs []error

	// A typo in a kind name ("cahce") must not be silently ignored.
	for _, key := range src.Keys("stack") {
		if len(p.drivers[Kind(key)]) == 0 && len(p.suggested[Kind(key)]) == 0 {
			errs = append(errs, fmt.Errorf("stack.%s: profile %q has no kind %q (kinds: %s)",
				key, p.name, key, joinKinds(p.KindsOffered())))
		}
	}

	plan := &Plan{Profile: p}
	for _, k := range p.KindsOffered() {
		ch := p.enabled[k]
		from := "profile"
		name, optional, set, err := setting(src, k)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if set {
			from = "config"
			ch.driver = name
			if optional != nil {
				ch.optional = *optional
			}
		}
		if isOff(ch.driver) {
			plan.Off = append(plan.Off, k)
			continue
		}
		d, ok := p.drivers[k][ch.driver]
		if !ok {
			if how, known := p.suggestion(k, ch.driver); known {
				errs = append(errs, fmt.Errorf("stack.%s: %q is a %s driver this service does not link in; %s",
					k, ch.driver, k, how))
				continue
			}
			errs = append(errs, fmt.Errorf("stack.%s: %q is not a %s driver in profile %q; choose one of: %s, or off",
				k, ch.driver, k, p.name, strings.Join(p.DriverNames(k), ", ")))
			continue
		}
		plan.Components = append(plan.Components, Component{Kind: k, Driver: d, Optional: ch.optional, From: from})
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if err := plan.order(); err != nil {
		return nil, err
	}
	return plan, nil
}

// setting reads stack.<kind> in either form.
func setting(src Source, k Kind) (name string, optional *bool, set bool, err error) {
	switch v := src.Value("stack." + string(k)).(type) {
	case nil:
		return "", nil, false, nil
	case string:
		return strings.TrimSpace(v), nil, true, nil
	case bool:
		if !v {
			return Off, nil, true, nil
		}
		return "", nil, false, fmt.Errorf("stack.%s: true is not a driver; name one", k)
	case map[string]any:
		use, _ := v["use"].(string)
		if use == "" {
			return "", nil, false, fmt.Errorf("stack.%s: the block form needs use: <driver>", k)
		}
		if o, ok := v["optional"]; ok {
			b, perr := asBool(o)
			if perr != nil {
				return "", nil, false, fmt.Errorf("stack.%s.optional: %w", k, perr)
			}
			optional = &b
		}
		return strings.TrimSpace(use), optional, true, nil
	default:
		return "", nil, false, fmt.Errorf("stack.%s: want a driver name, got %v", k, v)
	}
}

func asBool(v any) (bool, error) {
	switch b := v.(type) {
	case bool:
		return b, nil
	case string:
		return strconv.ParseBool(b)
	}
	return false, fmt.Errorf("want true or false, got %v", v)
}

// order sorts Components into dependency levels, and rejects a need on a kind
// that is off and a cycle of needs.
func (p *Plan) order() error {
	running := map[Kind]Component{}
	for _, c := range p.Components {
		running[c.Kind] = c
	}
	var errs []error
	for _, c := range p.Components {
		for _, need := range c.Driver.Needs {
			if _, ok := running[need]; !ok {
				errs = append(errs, fmt.Errorf("stack.%s: driver %q needs %s, which is off; enable it (stack: %s: <driver>)",
					c.Kind, c.Driver.Name, need, need))
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	placed := map[Kind]bool{}
	remaining := slices.Clone(p.Components)
	var ordered []Component
	var levels [][]Component
	for len(remaining) > 0 {
		var level, rest []Component
		for _, c := range remaining {
			ready := true
			for _, need := range c.Driver.Needs {
				if !placed[need] {
					ready = false
				}
			}
			if ready {
				level = append(level, c)
			} else {
				rest = append(rest, c)
			}
		}
		if len(level) == 0 {
			var names []string
			for _, c := range rest {
				names = append(names, c.Name())
			}
			return fmt.Errorf("stack: these components need each other, so none can start first: %s",
				strings.Join(names, "; "))
		}
		for _, c := range level {
			placed[c.Kind] = true
		}
		ordered = append(ordered, level...)
		levels = append(levels, level)
		remaining = rest
	}
	p.Components, p.Levels = ordered, levels
	return nil
}

// CheckConfig decodes and validates the config block of every component in
// the plan, without opening anything, so a rendered environment can be
// checked with no backend in reach. Drivers without a Config func are
// skipped; every problem is reported at once.
func (p *Plan) CheckConfig(src Source) error {
	var errs []error
	for _, c := range p.Components {
		if c.Driver.Config != nil {
			if err := src.Decode(c.Driver.section(), c.Driver.Config(), c.Driver.Defaults); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.Name(), err))
			}
		}
		if c.Driver.Check != nil {
			if err := c.Driver.Check(src); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.Name(), err))
			}
		}
	}
	return errors.Join(errs...)
}

// Running reports whether kind is part of the plan.
func (p *Plan) Running(k Kind) bool {
	return slices.ContainsFunc(p.Components, func(c Component) bool { return c.Kind == k })
}

// String renders the plan as a table, for the start-up log, config-check and
// `dx stack`.
func (p *Plan) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "profile %s", p.Profile.name)
	if p.Profile.summary != "" {
		fmt.Fprintf(&b, " — %s", p.Profile.summary)
	}
	b.WriteString("\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tDRIVER\tCHOSEN BY\tSTART WAVE\tALSO AVAILABLE")
	wave := map[Kind]int{}
	for i, lvl := range p.Levels {
		for _, c := range lvl {
			wave[c.Kind] = i + 1
		}
	}
	for _, k := range p.Profile.KindsOffered() {
		others := p.Profile.DriverNames(k)
		var comp *Component
		for i := range p.Components {
			if p.Components[i].Kind == k {
				comp = &p.Components[i]
			}
		}
		for _, s := range p.Profile.suggestedNames(k) {
			others = append(others, s+" (opt-in)")
		}
		if comp == nil {
			fmt.Fprintf(tw, "%s\toff\t\t\t%s\n", k, strings.Join(others, ", "))
			continue
		}
		others = slices.DeleteFunc(others, func(s string) bool { return s == comp.Driver.Name })
		driver := comp.Driver.Name
		if comp.Driver.Summary != "" {
			driver += " (" + comp.Driver.Summary + ")"
		}
		if comp.Optional {
			driver += ", optional"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", k, driver, comp.From, wave[k], strings.Join(others, ", "))
	}
	fmt.Fprintln(tw, "logging\tslog (built in)\t\t\t")
	fmt.Fprintln(tw, "telemetry\tOpenTelemetry (built in)\t\t\t")
	_ = tw.Flush()
	return b.String()
}

func joinKinds(ks []Kind) string {
	s := make([]string, len(ks))
	for i, k := range ks {
		s[i] = string(k)
	}
	return strings.Join(s, ", ")
}
