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
	const ErrEv = globalThis.ErrorEvent;
	const getter = (o, p) => Object.getOwnPropertyDescriptor(o, p).get;
	const prevented = getter(Event.prototype, 'defaultPrevented');
	// Looked at after the event has been to every handler. A message, not a
	// timer: a page can clear every timer.
	const ch = new MessageChannel();
	const post = ch.port2.postMessage.bind(ch.port2);
	const waiting = [];
	let next = 0;
	ch.port1.onmessage = () => {
		const [event, text] = waiting[next];
		waiting[next++] = null;
		if (apply(prevented, event, [])) say(text);
	};
	const describe = (v, uncaught) => {
		try {
			return v instanceof Err ? Str(v.stack || v) : uncaught + ' ' + Str(v);
		} catch {
			return uncaught;
		}
	};
	const later = (event, text) => {
		waiting[waiting.length] = [event, text];
		post(0);
	};
	const listen = addEventListener.bind(globalThis);
	listen('error', (e) => {
		// not a resource that failed to load, nor an event the page made up
		if (!e.isTrusted || !(e instanceof ErrEv)) return;
		// the browser's own notice, which is no exception
		if (e.message.startsWith('ResizeObserver loop')) return;
		later(e, describe(e.error ?? e.message, 'Uncaught'));
	}, true);
	listen('unhandledrejection', (e) => {
		if (e.isTrusted) later(e, describe(e.reason, 'Uncaught (in promise)'));
	}, true);
})();
