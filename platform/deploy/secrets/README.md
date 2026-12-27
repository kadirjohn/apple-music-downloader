# Secrets

This directory holds the platform's secret material. **Nothing in it is tracked** —
`.gitignore` excludes everything except this file.

Create both keys before the first start:

```bash
head -c 32 /dev/urandom | base64 > secrets/platform_master_key
head -c 32 /dev/urandom | base64 > secrets/platform_backup_key
chmod 600 secrets/platform_master_key secrets/platform_backup_key
```

`platform_master_key` seals bot tokens, Telegram chat ids and other at-rest secrets.
`platform_backup_key` encrypts snapshots and must stay separate from it, so a stolen
vault key cannot also read the backups. Changing either one makes the data it protects
unreadable, so rotate deliberately and keep an offline copy.
