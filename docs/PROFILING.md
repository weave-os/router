# Continuous profiling

The router can sample its own Go stacks and write them to private storage as
standard pprof files. It is off by default. There is no HTTP endpoint: a
profile leaves the process only through the configured store.

## Enable

Set `ROUTER_PROFILE_STORE_URI` to store allocation profiles. CPU profiles need a
second setting, because of the sonic problem described below.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ROUTER_PROFILE_STORE_URI` | *(off)* | `gs://bucket/prefix`, or `file:///absolute/directory` for local use. |
| `ROUTER_PROFILE_INTERVAL_SECONDS` | `600` | Time between captures, 60 to 1800. |
| `ROUTER_PROFILE_CPU_SECONDS` | `0` (off) | Length of each CPU capture, 1 to 30 and at most a tenth of the interval. Must be `0` on arm64. |
| `ROUTER_PROFILE_INUSE_SPACE` | `false` | `true` also stores live heap snapshots. |

Profiles are filed under `ROUTER_DEPLOYMENT_ENV` (or `ENVIRONMENT`), the service
name from `NAME`, and the revision from `ROUTER_SERVING_REVISION` or
`K_REVISION`. With no environment set, profiling logs an error and stays off
rather than mislabel its data. A bad setting never stops the router from booting.

Use a private bucket with public access prevention, a writer identity that can
only create objects, and a lifecycle rule for retention. The router never
deletes from a bucket. A local directory must grant no access to other users.
Whenever a profile is written, profiles in it are trimmed to 512 MiB and 14 days;
files that do not match the layout below are left alone.

### CPU profiles and sonic

A CPU profile interrupts the process 100 times per CPU second and walks the
stack of whatever is running. sonic's native JSON scanner, which the router
reaches through `internal/jsonpath`, describes its stack to Go incorrectly at a
few instructions. This affects any CPU profiler, not only this one.

- **arm64:** Go can misread a leftover value as a return address and stop the
  process with `fatal error: traceback stuck`. Nothing can recover from that
  error, so the router refuses CPU profiles on arm64. Asking for them there is a
  bad setting: it turns all profiling off, allocation profiles included.
- **amd64:** the wrapper sonic generates around the scanner is wrong at four
  instructions. The known effect is that about 0.3% of samples inside sonic lose
  their callers. No crash was seen, but only under emulation and without AVX2.
  Turn CPU profiles on for one non-production instance first, and repeat the
  check after a Go or sonic upgrade.

Allocation profiles are taken in Go code that allocates, never inside the
scanner. Race-detector builds use the portable scanner, so they cannot
reproduce either problem.

## Object layout

```text
v1/{environment}/{service}/{type}/{YYYY}/{MM}/{DD}/{HH}/{start}_{duration_ms}_{revision}_{commit}_{instance}.pb.gz
```

`start` is UTC (`20060102T150405.000Z`) and the date path comes from it. A
window can last up to an hour, so to find profiles overlapping a time range,
list from one hour before the range. `instance` is random for each process.
Objects are never replaced.

## Types and units

| Type | Values, in order | Meaning |
| --- | --- | --- |
| `cpu` | `samples/count`, `cpu/nanoseconds` | CPU time during the capture, sampled at 100 Hz. Divide by the captured duration to get average cores. |
| `alloc_space` | `alloc_objects/count`, `alloc_space/bytes` | Memory allocated between two captures, sampled about once every 2 MiB (the profile's `period`). |
| `inuse_space` | `inuse_objects/count`, `inuse_space/bytes` | Live heap at one moment. Never add snapshots together. |

Each file is a gzip `profile.proto` with function, file and line already
resolved. Read one with `go tool pprof -top file.pb.gz`. Pick columns by name:
the values are already scaled, so do not multiply by the sampling period.
`comments` hold the schema, environment, service, revision, commit, instance,
Go version, platform and `GOMAXPROCS`.

## Privacy

The writer rebuilds every sample from its stack and values alone, so pprof
labels never reach storage. Files hold code locations and the metadata above,
with no request content, headers, keys or customer identifiers.

## Cost

Measured in December 2026 on linux/arm64 (4 CPUs, 4 GiB) with synthetic load.
Native amd64 hardware and long-running processes have not been measured. The
noise row comes from an earlier build of this feature under the same load.

| Comparison | Router CPU | 95% interval |
| --- | --- | --- |
| Same build twice (noise) | +0.2% | -2.0% to +2.6% |
| Before this feature vs. profiling off | -0.8% | -2.5% to +0.8% |
| Off vs. allocation profiles | +2.3% | +0.4% to +4.3% |

Go's allocation sampler itself took 0.95% of router CPU (0.74% to 1.23%), so a
cost under 1% is not established. About half of that is a walk over every known
allocation site at each garbage collection, which may grow with uptime.

## Limits and failures

- A profile over 4 MiB compressed or 32 MiB uncompressed is dropped, not cut short.
  One already over 4 MiB when Go produces it is dropped before it is parsed. Go's
  heap profile covers the whole life of the process, so a process that passes that
  size stores no more allocation or heap profiles until it restarts.
- Each process stores at most 256 MiB per UTC day. A restart resets the count,
  so this does not cap a fleet.
- A write gets 15 seconds and one attempt. A failure logs `Profile dropped` and
  collection continues at the next interval. Gaps are normal. For a local
  directory the timeout cannot interrupt a hung disk, so collection waits until
  the disk recovers.
- Shutdown abandons the capture in progress and does not wait for it.

While profiling is on, the process samples heap allocations for its whole life
and forces one garbage collection per interval so that each allocation window
ends where its timestamp says. While it is off, `runtime.MemProfileRate` is 0.
If the store cannot be opened at startup, the router logs an error and turns
heap sampling off again.
