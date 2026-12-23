// Installed by render.go before any script of the page: tells naut about an
// error the page hides from the browser (window.onerror returning true,
// preventDefault on a rejection), which Runtime.exceptionThrown then never
// reports (#2119). One the page does not hide is left to that event.
(() => {
	const say = globalThis.__nautThrown;
	if (!say) return;
	delete globalThis.__nautThrown;
	// Taken now: the page may replace any of these later.
	const apply = Reflect.apply;
	const Str = String;
	const Err = Error;
	const startsWith = String.prototype.startsWith;
	const getter = (o, p) => Object.getOwnPropertyDescriptor(o, p).get;
	const prevented = getter(Event.prototype, 'defaultPrevented');
	const messageOf = getter(ErrorEvent.prototype, 'message');
	const errorOf = getter(ErrorEvent.prototype, 'error');
	const reasonOf = getter(PromiseRejectionEvent.prototype, 'reason');
	// Looked at after the event has been to every handler. A message, not a
	// timer: a page can clear every timer.
	const ch = new MessageChannel();
	const post = ch.port2.postMessage.bind(ch.port2);
	// Kept without an array or a prototype: the page can reach into both.
	const waiting = Object.create(null);
	let head = 0;
	let tail = 0;
	ch.port1.onmessage = () => {
		const w = waiting[head];
		delete waiting[head++];
		if (apply(prevented, w.event, [])) say(w.text);
	};
	const describe = (v, uncaught) => {
		try {
			return v instanceof Err ? Str(v.stack || v) : uncaught + ' ' + Str(v);
		} catch {
			return uncaught;
		}
	};
	const later = (event, text) => {
		waiting[tail++] = { event, text };
		post(0);
	};
	const listen = addEventListener.bind(globalThis);
	listen('error', (e) => {
		// not an event the page made up
		if (!e.isTrusted) return;
		let message, error;
		try {
			message = apply(messageOf, e, []);
			error = apply(errorOf, e, []);
		} catch {
			return; // not an ErrorEvent: a resource that failed to load
		}
		// the browser's own notice, which is no exception
		if (apply(startsWith, message, ['ResizeObserver loop'])) return;
		later(e, describe(error ?? message, 'Uncaught'));
	}, true);
	listen('unhandledrejection', (e) => {
		if (e.isTrusted) later(e, describe(apply(reasonOf, e, []), 'Uncaught (in promise)'));
	}, true);
})();
