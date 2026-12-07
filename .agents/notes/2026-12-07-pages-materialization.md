# Pages materialization and shared disk reserve

- OpenFlare #9, stage B. Legacy Pages previously downloaded the archive and extracted it outside the OFC device-level reservation ledger; its compressed and expanded bytes can coexist.
- Reserve their combined declared byte budget using the existing per-device ledger and configured reserve before network download; keep the reservation through blocking extraction and package disposal. This is conservative logical-byte admission, not a filesystem-wide guarantee or aggregate release quota.
- Replace a same-hash existing directory using Linux atomic exchange; an unsupported exchange fails without removing the current directory. Ordinary new-directory rename remains unchanged.
- Under the serial control-loop writer, reclaim at most one aged abandoned staging artifact before a needed materialization. Check directory types, ignore symlinks, preserve completed release directories and recent staging. This is not a general garbage collector for historical releases; that lifecycle and cross-process reader/retention guarantees remain open.
- Current Rust binary tests include reserve refusal, promotion failure preservation and aged staging cleanup. Fresh integrated native test binary passed 82/82 with matching cached dependency artifacts. Standard clean Cargo/CI build still required. No live changes, H3, or broker policy changes.

## Legacy Pages release retirement (follow-up)

- Identified unbounded retention on ordinary legacy Pages updates: prior cleanup removed completed hash directories only after conversion to OFPD. Added a post-publication reclamation path bound to the same serial Pages sync loop. It rechecks the durable pages/releases.json pointer, requires the pointer and candidate directories to have aged 15 minutes, preserves the current hash, the applied snapshot hash, two most recently materialized generations, plus all hashes referenced by snapshot.json and snapshot.previous.json.
- The cleanup is limited to one release per pass and one project every five seconds, with a per-project 60-second cooldown. It validates directory types, refuses symlinks, fails closed if a snapshot cannot be parsed, and never runs if pointer publication failed.
- New native Rust tests cover a newly changed pointer, multiple generations, oldest-first deletion, protected applied/previous snapshots, one-at-a-time removal, and a symlinked project root. Final validation on the working source passed 90/90 compiled Rust tests (using verified cached dependency artifacts). Real service-manager and clean Cargo/CI build still required.

- Review: the global releases.json mtime is shared by all projects and must not gate one project's GC; old release directory age, current/persisted snapshots, and two recent generations provide safety. The reclamation order rotates after the last cleaned project to avoid first-project starvation, and failed archive reservation still permits guarded old-release reclamation.
