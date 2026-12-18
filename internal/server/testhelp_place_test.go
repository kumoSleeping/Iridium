package server

import (
	"github.com/kumoSleeping/iridium/internal/machineid"
	"github.com/kumoSleeping/iridium/internal/place"
)

// atHost is path p at this test's Iridium's host, written whole (/@ir/host@<node>/p): every live of a
// test goes by this machine's name (join.MachineName) unless it is given one.
func atHost(p string) string { return place.Join(place.At("", machineid.Name()), p) }

// atComputer is path p at computer name of this test's Iridium, written whole.
func atComputer(name, p string) string { return place.Join(place.At(name, machineid.Name()), p) }

// atRef is computer name's place of this test's Iridium, written whole ("": its host).
func atRef(name string) string { return place.At(name, machineid.Name()) }
