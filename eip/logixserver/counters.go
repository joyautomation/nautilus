package logixserver

import (
	"encoding/binary"
	"sync"

	"github.com/joyautomation/nautilus/eip/cip"
)

// classChangeCounters is the class a controller's change counters are read
// from (eip/logix Controller.ChangeSignature).
const classChangeCounters uint16 = 0xAC

// Counters are a controller's change counters. An online edit moves Edits by
// 2; a download sets it to 0 and gives the last three new values.
type Counters struct {
	Edits, Second           uint16 // attributes 1 and 2
	Download, Fourth, Tenth uint32 // attributes 3, 4 and 10
}

// countersObject answers a GetAttributeList of the change counters. Until
// SetCounters it refuses, as a controller without them does.
type countersObject struct {
	mu     sync.Mutex
	c      Counters
	status uint8 // the refusal, StatusSuccess for none
	has    bool
	next   []Counters // answered once each, before c
	reads  int
}

// SetCounters gives the server change counters, or new values for them.
func (s *Server) SetCounters(c Counters) {
	s.counters.mu.Lock()
	defer s.counters.mu.Unlock()
	s.counters.c, s.counters.has, s.counters.status = c, true, cip.StatusSuccess
}

// QueueCounters gives values the next reads answer, one each, before the
// value set.
func (s *Server) QueueCounters(c ...Counters) {
	s.counters.mu.Lock()
	defer s.counters.mu.Unlock()
	s.counters.next = append(s.counters.next, c...)
}

// CounterReads is how many reads of the change counters were answered, or
// refused.
func (s *Server) CounterReads() int {
	s.counters.mu.Lock()
	defer s.counters.mu.Unlock()
	return s.counters.reads
}

// RefuseCounters makes a read of the change counters answer status, until
// SetCounters: a controller in a download says StatusDeviceStateConflict.
func (s *Server) RefuseCounters(status uint8) {
	s.counters.mu.Lock()
	defer s.counters.mu.Unlock()
	s.counters.status = status
}

func (o *countersObject) HandleService(service uint8, instance uint32, _ uint32, data []byte) cip.MessageRouterResponse {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reads++
	switch {
	case o.status != cip.StatusSuccess:
		return cip.MRError(service, o.status)
	case !o.has || instance != 1:
		return cip.MRError(service, cip.StatusPathDestUnknown)
	case service != cip.ServiceGetAttributeList:
		return cip.MRError(service, cip.StatusServiceNotSupported)
	case len(data) < 2 || len(data) < 2+2*int(binary.LittleEndian.Uint16(data)):
		return cip.MRError(service, cip.StatusInvalidParameter)
	}
	c := o.c
	if len(o.next) > 0 {
		c, o.next = o.next[0], o.next[1:]
	}
	n := int(binary.LittleEndian.Uint16(data))
	out := u16(uint16(n))
	for i := range n {
		id := binary.LittleEndian.Uint16(data[2+2*i:])
		var v []byte
		switch id {
		case 1:
			v = u16(c.Edits)
		case 2:
			v = u16(c.Second)
		case 3:
			v = u32(c.Download)
		case 4:
			v = u32(c.Fourth)
		case 10:
			v = u32(c.Tenth)
		default:
			out = append(append(out, u16(id)...), u16(uint16(cip.StatusAttrNotSupported))...)
			continue
		}
		out = append(append(append(out, u16(id)...), 0, 0), v...)
	}
	return cip.MROK(service, out)
}
