package facade

import "time"

// The program plane's source after a change made elsewhere.
//
// The plane's source is what the controller runs: the project's file at
// startup, then what each deploy through the plane sent. A change made
// elsewhere (an edit in Studio 5000, a deploy from a terminal) and the pull
// that brings it into the project do not go through the plane, so without
// more the source would stay what the plane last sent, and the editor
// would say the controller runs another program than the project's when
// both hold the same.
//
// ProgramPlane.Agreed reads the project's record of what the controller
// held (logix-pulled.json, written by a pull, an import and every deploy):
// when it says the controller held exactly the program file now on disk,
// and the controller was read for it after what the plane knows, the plane
// takes that file for its source, or the time alone when the file is its
// source already (a pull that changed nothing in it ends the window below).
// A change the watch of the controller's code told of after the read keeps
// the source as it is: the controller moved again
// since that pull, and the next pull says what it holds. Between such a
// change and its pull, GET /api/program says changedOutside.

// refresh takes what Agreed says for the source when it is newer than what
// the plane knows, and answers when the watch last told of a change made
// elsewhere (zero for none). It takes p.mu; Agreed and outside run before,
// without it.
func (p *programPlane) refresh() time.Time {
	var outside time.Time
	if p.outside != nil {
		outside = p.outside()
	}
	if p.rec != nil || p.cfg.Agreed == nil {
		return outside
	}
	src, at, ok := p.cfg.Agreed()
	if !ok {
		return outside
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.busy && at.After(p.lastAt) && !outside.After(at) {
		p.source, p.lastAt = src, at
	}
	return outside
}
