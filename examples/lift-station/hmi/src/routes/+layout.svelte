<script lang="ts">
	// App shell: a bar across the top (the station, the view switch between
	// the P&ID, 3D and diagnostics pages, the alarm banner and ack, the
	// connection) over a page that fills the rest of the window. The bar is
	// one row: the station left, the views in the middle, the status right;
	// the description gives way first, and only a phone-width window wraps
	// the status onto a row of its own. The alarm banner opens the alarms
	// panel (AlarmsPanel) over any of them. Also the
	// plumbing every page needs: theme tokens, the realtime client's
	// lifecycle, and the one shared confirm dialog every irreversible action
	// (ack, reset) routes through.
	import '@joyautomation/nautilus-hmi/theme.css';
	import '@joyautomation/nautilus-hmi/fonts.css';
	import './app.css';
	import { onMount } from 'svelte';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { theme, createAuth, ConfirmDialog, AlarmBanner, AckButton, StatusPill, ThemeSwitch, AccountChip, ReferralBanner, StuckBanner } from '@joyautomation/nautilus-hmi';
	import AlarmsPanel from '$lib/AlarmsPanel.svelte';
	import { rt, alarms } from '$lib/client.svelte';

	let { children } = $props();
	// The alarm banner opens the alarms panel, over whichever view is up.
	let alarmsOpen = $state(false);
	// Sign-in (an auth: block): asks for the password in the confirm dialog
	// when an elevated action needs it, follows a sign-out and a standby's
	// referral. Without auth: it does nothing.
	const auth = createAuth();
	onMount(() => {
		theme.init();
		void auth.start();
		rt.start();
		void alarms.start();
		return () => {
			auth.stop();
			rt.stop();
			alarms.stop();
		};
	});

	// The query string rides along (the nautilus playground names its
	// engine in it), so a reload on any page still finds the controller.
	const VIEWS = [
		{ id: '/', href: resolve('/'), label: 'P&ID' },
		{ id: '/3d', href: resolve('/3d'), label: '3D' },
		{ id: '/diagnostics', href: resolve('/diagnostics'), label: 'Diagnostics' }
	];
</script>

<!-- Mounted ONCE, app-wide: every `await confirm({…})` anywhere renders here. -->
<ConfirmDialog />

<div class="app">
	<header class="bar">
		<div class="title">
			<b>Lift Station</b>
			<span>Duplex sewage lift station, Pump 1 and Pump 2 sharing duty</span>
		</div>
		<nav class="views" aria-label="Views">
			{#each VIEWS as v (v.id)}
				<a href={v.href + page.url.search} aria-current={page.route.id === v.id ? 'page' : undefined}>{v.label}</a>
			{/each}
		</nav>
		<div class="status">
			<AlarmBanner summary={alarms.summary} compact onclick={() => (alarmsOpen = !alarmsOpen)} />
			<AckButton alarms={alarms.active} ids={['*']} size="md" onack={(ids, by) => alarms.ack(ids, by)} />
			<StatusPill kind={rt.connected ? 'good' : 'critical'} label={rt.connected ? 'Connected' : 'Offline'} />
			<AccountChip />
			<ThemeSwitch />
		</div>
	</header>
	<ReferralBanner />
	<StuckBanner frame={rt.frame} />
	<main class="view">
		{@render children()}
		<AlarmsPanel bind:open={alarmsOpen} />
	</main>
</div>

<style>
	.app {
		height: 100vh;
		height: 100dvh;
		display: flex;
		flex-direction: column;
	}
	.bar {
		display: flex;
		align-items: center;
		gap: 12px 20px;
		flex-wrap: wrap;
		padding: 10px 16px;
		font-size: 1rem;
		border-bottom: 1px solid var(--border);
		background: var(--surface);
	}
	/* The station and the status share what the views leave, equally, so
	   the views sit in the middle while both sides have room; the status
	   never shrinks below its contents, and the description truncates. */
	.title {
		flex: 1 1 0;
		display: flex;
		align-items: baseline;
		gap: 10px;
		min-width: 0;
	}
	.title b {
		font-size: 1.125rem;
		font-weight: 680;
		white-space: nowrap;
	}
	.title span {
		font-size: 1rem;
		color: var(--ink-2);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.views {
		flex: none;
		display: flex;
		gap: 2px;
		padding: 2px;
		border: 1px solid var(--border);
		border-radius: 8px;
		background: var(--surface-2);
	}
	.views a {
		padding: 4px 12px;
		border-radius: 6px;
		font-size: 1rem;
		font-weight: 600;
		color: var(--ink-2);
		text-decoration: none;
	}
	.views a:hover {
		color: var(--ink);
	}
	.views a[aria-current='page'] {
		background: var(--s1);
		color: var(--bg);
	}
	.status {
		flex: 1 1 0;
		min-width: max-content;
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 10px;
	}
	.view {
		flex: 1;
		min-height: 0;
		position: relative;
		/* Pages scroll inside themselves; a panel sliding in from off the
		   edge must not scroll the window sideways. */
		overflow: hidden;
	}
	@media (max-width: 900px) {
		.title span {
			display: none;
		}
	}
	/* A phone: the status row would be wider than the window (max-content),
	   clipping the signed-in name and Sign out. Let it take a row of its own
	   and wrap, the account chip's name truncating before Sign out does. */
	@media (max-width: 600px) {
		.bar {
			padding: 8px 12px;
		}
		.title {
			flex: 1 1 100%;
		}
		.views {
			flex: 1 1 auto;
		}
		.views a {
			flex: 1;
			text-align: center;
		}
		.status {
			flex: 1 1 100%;
			min-width: 0;
			flex-wrap: wrap;
			justify-content: flex-start;
		}
	}
</style>
