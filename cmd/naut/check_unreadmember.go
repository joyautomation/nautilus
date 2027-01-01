package main

import (
	"fmt"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// unreadMemberRule is the ID of the warning that a written tag goes to a
// member of a Sparkplug template the host never reads: no struct tag binds
// the template's metric, so the node's value has nowhere to arrive,
// <tag>__ReportedGood stays FALSE and the tag itself is never Good. Like
// tags/declared-unbound, a pragma on the tag's own entry switches it off.
const unreadMemberRule = "sparkplug/member-unread"

// unreadMembers maps each such tag of the project's Sparkplug hosts, by name
// key, to what to say of it.
func unreadMembers(d nio.Driver) map[string]string {
	out := map[string]string{}
	var walk func(nio.Driver)
	walk = func(d nio.Driver) {
		switch v := d.(type) {
		case *nio.Multi:
			for _, c := range v.Children() {
				walk(c.Driver)
			}
		case interface{ UnreadMembers() map[string]string }:
			for tag, metric := range v.UnreadMembers() {
				out[ir.NameKey(tag)] = fmt.Sprintf("%s writes a member of template metric %s, which no struct tag reads, so its value never comes back: "+
					"%s__ReportedGood stays FALSE and %s is never Good; bind the whole metric to a struct tag in the Sparkplug manifest, "+
					"or say why not on the tag's entry: # (* @allow %s: why *)", tag, metric, tag, tag, unreadMemberRule)
			}
		case interface{ Unwrap() nio.Driver }:
			walk(v.Unwrap())
		}
	}
	walk(d)
	return out
}
