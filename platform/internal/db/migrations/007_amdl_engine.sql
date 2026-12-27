-- 007_amdl_engine: source_id is a comma-separated provider allowlist; an empty
-- value keeps the profile generic. The real AMDL engine produces ALAC in an M4A
-- container, while the existing fixture, upload and licensed-remote sources use WAV.

ALTER TABLE quality_profiles ADD COLUMN source_id TEXT NOT NULL DEFAULT '';

UPDATE quality_profiles SET source_id = 'fixture,upload,licensed_remote'
WHERE code = 'wav-pcm-v1';

INSERT INTO quality_profiles (id, code, source_id, display_name, expected_codec,
  expected_container, quality_json, version, enabled, created_at)
VALUES ('prf_alac_lossless', 'alac-lossless-v1', 'apple_music', 'ALAC Lossless',
  'alac', 'm4a', '{}', 1, 1, 0);
