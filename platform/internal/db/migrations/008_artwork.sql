-- 008_artwork: authoritative Apple album artwork template for catalog display.
-- The remote URL stays server-side; member/guest DTOs expose only a same-origin
-- artwork endpoint and the image proxy confines fetches to Apple's CDN.

ALTER TABLE tracks ADD COLUMN artwork_url TEXT NOT NULL DEFAULT '';
