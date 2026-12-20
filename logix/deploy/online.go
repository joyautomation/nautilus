package deploy

import (
	"context"
	"errors"
	"fmt"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// routineImport is one routine's online import, staged and planned.
type routineImport struct {
	// project is the uploaded project it goes through, file the staged
	// partial, both in the agent's work directory.
	project, file string
	// rungs says the partial is a rung import (ladder), which replaces the
	// running rungs the routine has now; any other language imports the
	// routine into its program.
	rungs   bool
	running int
	// replaced is what the report counts for a routine import.
	replaced uint32
	// refused, when set, is asked about an import the SDK answered it did
	// not make: nil when the controller holds it all the same, and it is
	// then verified like any other. Unset, the SDK's word stands.
	refused func(ctx context.Context, cause error) error
}

// importOnline is the part every one-shot online edit shares: open the
// uploaded project, go online, read the controller's change counters again,
// record the edit, import with FinalizeEdits, then verify. From the import
// on it runs to its end on the write's own context, and a failure is in
// doubt (outcome.go, #1404).
func importOnline(ctx context.Context, o Options, rep *Report, im routineImport, logf func(string, ...any), verify func(context.Context) error) error {
	s, err := o.Client.Open(ctx, im.project)
	if err != nil {
		return err
	}
	defer s.Close(context.Background())
	if _, err := s.SetCommPath(ctx, o.Target.CommPath); err != nil {
		return err
	}
	if _, err := s.GoOnline(ctx); err != nil {
		return fmt.Errorf("go online: %w", err)
	}
	mode, _ := s.Mode(ctx)
	rep.ModeBefore = string(mode)
	if err := ctx.Err(); err != nil {
		_, _ = s.GoOffline(context.Background())
		return err
	}
	if err := rep.recheckSignal(ctx, o); err != nil {
		_, _ = s.GoOffline(context.Background())
		return err
	}
	if !rep.signalOK {
		logf(unguardedEdit, rep.signalNote)
	}
	if rep.who == nil {
		// A pinned serial that was read when the run began and not for the
		// plan: nothing says the pinned unit is still the one there.
		if err := serialPinned(o.Target.Serial, "", rep.whoNote); err != nil {
			_, _ = s.GoOffline(context.Background())
			return err
		}
		logf(unknownController, rep.whoNote)
	}
	if err := sameController(ctx, o.Client, o.Target.CommPath, rep.who); err != nil {
		_, _ = s.GoOffline(context.Background())
		return err
	}
	if err := beforeEdit(o.BeforeEdit, rep, logf); err != nil {
		_, _ = s.GoOffline(context.Background())
		return err
	}
	wctx, cancel := committed(ctx)
	defer cancel()
	replaced := im.replaced
	step := "online routine import"
	var evs []logixd.Event
	if im.rungs {
		step = "online rung import"
		var ir logixd.ImportRungsResult
		ir, evs, err = s.ImportRungs(wctx, logixd.RoutinePath(rep.Program, rep.Routine), 0, uint32(im.running), im.file, logixd.FinalizeEdits)
		replaced = ir.ReplaceCount
	} else {
		// A routine imports INTO its program (the container), never onto
		// its own path.
		evs, err = s.ImportWithTarget(wctx, logixd.ProgramPath(rep.Program), rep.Routine, im.file, logixd.FinalizeEdits)
	}
	if err != nil {
		_, _ = s.GoOffline(context.Background())
		err = importFailed(step, err, evs)
		if unsettled(err) {
			return &OutcomeUnknownError{Step: step, Err: err}
		}
		// The SDK's word that the import did not take (a rung that does not
		// verify, say): nothing changed, unless the controller says else.
		// With no read of the controller here (refused unset) the SDK's
		// word is not certain, so the error is not an UnchangedError: a
		// caller that kept a record aside leaves it cleared.
		if im.refused == nil {
			return err
		}
		if err := im.refused(wctx, err); err != nil {
			// A refused() that looked and found the routine unchanged is
			// certain; one that is itself in doubt is not.
			if ou := (*OutcomeUnknownError)(nil); errors.As(err, &ou) {
				return err
			}
			return &UnchangedError{err}
		}
		rep.Applied, rep.Replaced = Online, replaced
		if im.rungs {
			rep.Replaced = uint32(im.running)
		}
		logf("online edit live: %s/%s replaced online, though the import was answered with an error", rep.Program, rep.Routine)
		return verify(wctx)
	}
	if err := checkImport(step, evs); err != nil {
		// The routine went in; its import log says something did not (a
		// tag's data, an error): in doubt, as on the session path.
		_, _ = s.GoOffline(context.Background())
		return &OutcomeUnknownError{Step: step, Err: err}
	}
	after, merr := s.Mode(wctx)
	modeUnread(rep, merr, false, logf)
	_, _ = s.GoOffline(context.Background())
	rep.Applied, rep.Replaced, rep.ModeAfter = Online, replaced, string(after)
	logf("online edit live: %s/%s replaced online (FinalizeEdits), controller %s → %s", rep.Program, rep.Routine, mode, after)
	return verify(wctx)
}

// editSignal reads who the comm path reaches and the change counters an
// online edit rests on, before its upload: importOnline reads them again just before the import, and an edit
// made in between from elsewhere (Studio, another nautilus) refuses this
// one. why is the reason they cannot be used, "" when they can.
func (rep *Report) editSignal(ctx context.Context, o Options) (why string) {
	rep.readSignal(ctx, o)
	rep.who, rep.whoNote = readIdentity(ctx, o.Client, o.Target.CommPath)
	rep.bindSignal(rep.who, rep.whoNote)
	if rep.signalOK {
		return ""
	}
	return rep.signalNote
}

// unguardedEdit is the one line a one-file online edit says when it goes
// without the change counters.
const unguardedEdit = "NOT CHECKED: a change made to the controller from elsewhere (Studio, say) between the upload and this edit would be replaced: %s"
