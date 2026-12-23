-- 003_seed_delivery_policies: the five admin-selectable storage presets.
-- ordered_capabilities_json is the preference order the delivery planner walks.

INSERT INTO delivery_policies (id, name, mode_preset, ordered_capabilities_json, allow_fallback, version, enabled, created_at) VALUES
  ('dlp_telegram_only',  'Telegram Only',                 'telegram_only',
   '["telegram_native"]', 0, 1, 1, 0),
  ('dlp_telegram_first', 'Telegram First + Web Fallback', 'telegram_first_web_fallback',
   '["telegram_native","local_ephemeral"]', 1, 1, 1, 0),
  ('dlp_download_only',  'Download Only',                 'download_only',
   '["local_ephemeral"]', 0, 1, 1, 0),
  ('dlp_local_library',  'Local Library',                 'local_library',
   '["local_library","local_ephemeral"]', 1, 1, 1, 0),
  ('dlp_remote_web',     'Remote Web / Hybrid',           'remote_web_hybrid',
   '["web_remote","telegram_native"]', 1, 1, 1, 0);

INSERT INTO storage_policy (singleton_id, preset, ordered_capabilities_json, allow_fallback,
                            fallback_consent_required, ephemeral_ttl_seconds, grant_ttl_seconds,
                            library_enabled, library_retention_days, version, updated_at)
VALUES (1, 'telegram_first_web_fallback', '["telegram_native","local_ephemeral"]', 1, 1, 900, 300, 0, 0, 1, 0);

-- Default provider limit policy: fixed 30s cooldown, conservative.
INSERT INTO limit_policies (id, scope_type, scope_id, daily_budget, window_seconds,
    min_interval_seconds, fixed_cooldown_seconds, transient_base_wait_seconds,
    transient_max_wait_seconds, success_hold_down_seconds, mode, max_attempts,
    max_concurrent, version, updated_at)
VALUES ('lpl_default_provider', 'provider', 'default', 200, 86400, 1, 30, 60, 3600, 0, 'fixed', 3, 1, 1, 0);
INSERT OR IGNORE INTO limit_state (policy_id, next_allowed_at, cooldown_until, consecutive_transient_count, updated_at)
VALUES ('lpl_default_provider', 0, 0, 0, 0);

-- Default quality profiles for the fixture provider.
INSERT INTO quality_profiles (id, code, display_name, expected_codec, expected_container, quality_json, version, enabled, created_at) VALUES
  -- The offline fixture source produces PCM WAV, so only the matching profile is
  -- enabled by default. Operators enable the others once a source that can produce
  -- those containers is configured; a profile the active source cannot satisfy would
  -- only ever fail verification.
  ('prf_aac_web',   'aac-web-v1',   'AAC 256kbps', 'aac',  'm4a', '{"bitrate_kbps":256}', 1, 0, 0),
  ('prf_flac_loss', 'flac-lossless-v1', 'FLAC Lossless', 'flac', 'flac', '{}', 1, 0, 0),
  ('prf_wav_pcm',   'wav-pcm-v1',   'WAV PCM 44.1k', 'pcm_s16le', 'wav', '{"sample_rate_hz":44100,"bit_depth":16,"channels":2}', 1, 1, 0);

INSERT INTO tag_templates (id, name, template, revision, active) VALUES
  ('tgt_default', 'Default', '{artist}_{title}_{short_track_id}', 1, 1);
