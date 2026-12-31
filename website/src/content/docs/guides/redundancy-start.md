---
title: Redundancy
description: The short path to a redundant controller — set up a pair, on Kubernetes or without it, check that it is healthy, fail over and deploy a new version.
---

With `redundancy:`, one controller scans (the **leader**) and another stands
by. When the leader stops, the standby takes over, and `retain:` keeps
setpoints across the change. Run it [on Kubernetes](#on-kubernetes), or as a
**pair** [without Kubernetes](#without-kubernetes). This page is the steps;
the [reference](/guides/redundancy/) has every rule, limit and command.

## On Kubernetes

```sh
naut new plant --template minimal --deploy
```

The project comes with `retain: {}` and `redundancy: {}` in `nautilus.yaml`,
a `Dockerfile`, a workflow that pushes the image to GHCR, and
`deploy/k8s.yaml`: two replicas, their RBAC and a Service. Push the project
to GitHub so the image gets built, set `image:` in `deploy/k8s.yaml` to it,
then (if the package is private, the Deployment also needs an image pull
secret):

```sh
kubectl apply -f deploy/k8s.yaml
```

The scaffold sets no `NAUTILUS_TOKEN`, so anything that reaches the Service
can write tags. Add one to the Deployment from a Secret before it controls
anything.

**Check it** (both pods Ready, and the Lease names the leader), and **fail
over** by deleting the leader's pod. A clean shutdown hands the lease over, and
the standby takes it on its next 1 s tick:

```sh
kubectl get pods -l app=plant
kubectl get lease plant
kubectl delete pod <leader-pod>
```

**Deploy a new version** by image sha (the workflow has this step commented
out, to uncomment once it has a `KUBE_CONFIG` secret). First
`naut pull --host <service address>` any online edits and commit them,
before you push the change that builds the image: a deploy of a changed
program replaces them.

```sh
kubectl set image deployment/plant controller=ghcr.io/YOUR_ORG/plant:<sha>
kubectl rollout status deployment/plant
```

On Kubernetes the new leader starts its program state from the field, and
only what `retain:` keeps comes over. The `naut redundancy` commands are for
a pair, not for this mode.

## Without Kubernetes

You need two Linux boxes with systemd for the controllers, a third box for
the witness, and `naut` [installed](/learn/getting-started/install/) on your
machine and on the witness. Here they are `192.0.2.11` (a), `192.0.2.12` (b)
and `192.0.2.13` (witness). All three reach each other on the peer ports
(9450, and the witness's 9460), and the two controllers on their API port
(8080). The SSH user on each controller must be root, have `sudo` without a
password, or use the
[release helper](/guides/deployment/#with-sudo-for-one-command-only-the-release-helper).
Install each box from scratch; never clone one controller to make the other
([why](/guides/redundancy/#re-commissioning-a-controller-by-hand)).

### 1. Add the pair to the project

In a project (`naut new plant --template minimal` makes one), add these
sections to `nautilus.yaml`, and change `server.addr`:

```yaml
retain: {}                 # setpoints survive restarts and takeovers
redundancy:
  peers:
    a: 192.0.2.11:9450     # each controller's own address
    b: 192.0.2.12:9450
  witness: 192.0.2.13:9460

server:
  addr: ":8080"            # a pair member bound to localhost only is refused
```

```sh
naut check
```

### 2. Draw the pair's secrets

```sh
mkdir -p pair-env
naut redundancy new-pair --dir ./pair-env
t=$(openssl rand -hex 32)
echo "NAUTILUS_TOKEN=$t" >> pair-env/a.env
echo "NAUTILUS_TOKEN=$t" >> pair-env/b.env
```

Keep the token (`$t`) in a password manager: the operator commands need it
(with an `auth:` block, use [sign-ins and roles](/guides/auth/#a-redundant-pair)
instead). Copy each file to its own box as `/etc/nautilus/env`. `a.env` and
`b.env` differ: never copy one to both. For a:

```sh
scp pair-env/a.env admin@192.0.2.11:
ssh -t admin@192.0.2.11 'sudo install -D -m 600 a.env /etc/nautilus/env && rm a.env'
```

Do the same with `b.env` on b and `witness.env` on the witness, then delete
`pair-env/` from your machine.

### 3. Start the witness and the controllers

Do this, and step 4, on a trusted network: the members pin each other's keys
the first time they talk ([Peer TLS](/guides/redundancy/#peer-tls)).

On the witness, run `naut witness` as a service. For example, with `naut` in
`/usr/local/bin`, in
`/etc/systemd/system/nautilus-witness.service`:

```ini
[Unit]
Wants=network-online.target
After=network-online.target

[Service]
ExecStart=/usr/local/bin/naut witness
EnvironmentFile=/etc/nautilus/env
StateDirectory=nautilus-witness
DynamicUser=yes
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl enable --now nautilus-witness
```

Then, from the project's directory on your machine,
[install the controllers](/guides/deployment/#to-a-box-over-ssh) over SSH:

```sh
naut deploy install admin@192.0.2.11
naut deploy install admin@192.0.2.12
```

### 4. Commission

A new pair elects no leader until you commission it, once:

```sh
export NAUTILUS_TOKEN=...   # the token from step 2
naut redundancy --url http://192.0.2.11:8080 commission
```

Over plain HTTP the token crosses the network in the clear, so set up
[HTTPS](/guides/deployment/#https) for anything but a bench. The
`naut redundancy` commands then take `https://` URLs, and `--ca-file` for your
own CA.

### Check it is healthy

```sh
naut redundancy --url http://192.0.2.11:8080 status
naut redundancy --url http://192.0.2.12:8080 status
```

Look for:

- both name the same leader;
- `operator-intent log: synced`;
- `state stream: sending` on the leader and `in-sync` on the standby;
- no `warning:` lines;
- under `peer keys`, each box's own fingerprint is what the others pinned (the
  witness prints its own when it starts: `journalctl -u nautilus-witness`).

### Fail over, or switch over

A failover needs no command: stop or lose the leader and the standby takes
over (about 1 s at the default lease). To move the lead on purpose, before
servicing the leader say:

```sh
naut redundancy --url http://192.0.2.11:8080 switchover
```

The standby takes over **hot**: timers, counters and steps go on. The command
is refused, saying why, unless the standby is ready
([Planned switchover](/guides/redundancy/#planned-switchover)). After a
failover the lead stays where it is, unless you set up
[failback](/guides/redundancy/#failback-opt-in).

### Deploy a new version

Before a nautilus upgrade, read the release notes and the upgrade notes under
[A redundant pair without Kubernetes](/guides/redundancy/#a-redundant-pair-without-kubernetes)
and [Peer TLS](/guides/redundancy/#peer-tls). Some releases need the witness
upgraded first or last: follow their order. A release that changes the vote
protocol uses the order below, but control stops while the witness restarts, so
plan a window and keep the time between steps 3 and 5 short.

1. `naut pull --host 192.0.2.11` any online edits into git: a deploy of a
   changed program replaces them.
2. Run `status` and find the standby. Here it is b.
3. Update it. The leader keeps leading:

   ```sh
   naut deploy update admin@192.0.2.12
   ```

4. Run `status` on b and wait for `state stream: in-sync`. If this version
   changes the tags, the tasks, or a program's variables or its code, it says
   `layout-differs` until the leader is updated too: read the reason it prints,
   and expect a cold takeover. Stop and fix anything else.
5. If this is a new nautilus release, and its notes name no other order,
   [install the new `naut`](/learn/getting-started/install/) on the witness,
   run `sudo systemctl restart nautilus-witness` and check it is running.
6. Update the leader. Its restart is the takeover:

   ```sh
   naut deploy update admin@192.0.2.11
   ```

7. Run `status` again.

**Expect a cold takeover** when the program, the tags or the nautilus version
changed:
program state starts again from the field, `FIRST_SCAN()` is TRUE, and only
[retained values](/guides/redundancy/#retained-state) come over. `in-sync`
before the leader's update does not mean the takeover will be hot. If the outputs
should wait until the program is ready, set up
[the takeover hold](/guides/redundancy/#the-takeover-hold).

## Where to go in the reference

- What a takeover keeps and loses:
  [A redundant pair without Kubernetes](/guides/redundancy/#a-redundant-pair-without-kubernetes)
- Choosing the lease, and long scans:
  [Scan time and the lease](/guides/redundancy/#scan-time-and-the-lease)
- A replaced box or lost state directory:
  [Re-commissioning](/guides/redundancy/#re-commissioning-a-controller-by-hand),
  [Peer TLS](/guides/redundancy/#peer-tls)
- One address for clients (floating IP):
  [Redundancy](/guides/redundancy/#redundancy)
