# Backup and restore

## What is backed up

Metadata only, by default:

- schema and migration version
- users, roles, permissions, sessions policy, invites
- tracks, source mappings, tags, rights policies and versions
- assets and location **references** (never media bytes)
- requests, jobs, deliveries, queue lanes, limit/cooldown state
- Telegram bot records (ciphertext only) and native file references
- audit log and aggregated metrics within retention

Not backed up: staging bytes, plaintext download grants, the master key, credentials.

## Encryption

Set `PLATFORM_BACKUP_KEY_FILE` (a mounted secret) or `PLATFORM_BACKUP_PASSPHRASE`. When
set, every snapshot is sealed with AES-256-GCM under a key derived from that passphrase
(HKDF-SHA256, fresh salt per backup, 1 MiB authenticated chunks). The plaintext snapshot
never outlives the call, so no unencrypted copy is left on disk.

This is deliberately a **separate secret from `PLATFORM_MASTER_KEY`**: losing or
rotating the vault key must never strand a backup, and a stolen backup must never yield
the vault key. Keep both in different places — losing the backup passphrase makes the
snapshots unrecoverable by design.

## Taking a backup

```
platform backup --kind manual
```

Uses SQLite `VACUUM INTO`, which writes a single consistent file from a live WAL
database — copying the `.db` file directly can capture a torn state. The run is
recorded in `backup_runs` with its SHA-256 and byte size, and a sidecar manifest lists
the schema version and row counts of the policy-relevant tables. Snapshots and
manifests are created `0600`.

## Validating a restore

```
platform restore-check --id <backup_id>
```

```
platform restore-check --id <backup_id>
```

Copies the snapshot into an isolated temporary directory, verifies the checksum,
runs `PRAGMA integrity_check` and a foreign-key check, reads the schema version, and
compares row counts with the manifest. It never opens or writes the production
database. A report with `ok:false` means the backup must not be used.

## Restoring production

Only with explicit operator approval, following the spec's procedure: verify the
backup, stop the platform, take a rollback snapshot of the current database, swap in
the restored file, revoke all sessions and download grants, then let the platform
start so it can recover leases and replay rights tombstones.
