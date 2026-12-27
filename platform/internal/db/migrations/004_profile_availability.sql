-- 004_profile_availability: only enable quality profiles the configured source can
-- actually produce. The offline fixture source renders PCM WAV, so the AAC and FLAC
-- profiles stay defined (operators re-enable them when a matching source is added)
-- but are not offered to users, because every acquisition against them would fail
-- verification. Profile rows are never deleted: existing assets keep their reference.

UPDATE quality_profiles SET enabled = 0 WHERE code IN ('aac-web-v1', 'flac-lossless-v1');
UPDATE quality_profiles SET enabled = 1 WHERE code = 'wav-pcm-v1';
