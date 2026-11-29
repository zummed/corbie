package plugin

import (
	"context"
	"maps"
	"net"
	"slices"
)

// StandIn puts a stand-in in place of the network for every job of this
// process: names gives the addresses a name has, and connect opens a
// connection to an address. Every check is made as on the real network,
// on the name and on the addresses given. It is for tests that run
// scripts as they are written, against servers of the tests' own.
func StandIn(names func(ctx context.Context, host string) ([]string, error), connect func(ctx context.Context, address string) (net.Conn, error)) {
	lookup, dial = names, connect
}

// Scripted makes a call as a script makes it, for tests that call a plugin
// with no script: each Go map in the first thing and in the options is
// given as an Ordered, with its keys sorted.
func (c *Call) Scripted(job *Job, module, name string, first any, options Options) (any, error) {
	given := Options{}
	for option, value := range options {
		given[option] = scripted(value)
	}
	return c.Invoke(job, module, name, scripted(first), given)
}

func scripted(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := NewOrdered()
		for _, k := range slices.Sorted(maps.Keys(v)) {
			out.Set(k, scripted(v[k]))
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = scripted(item)
		}
		return out
	}
	return v
}
