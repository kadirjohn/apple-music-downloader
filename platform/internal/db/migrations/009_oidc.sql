-- 009_oidc: external OIDC identity linkage on users.
--
-- Local-only accounts keep oidc_issuer and oidc_subject NULL. A partial unique
-- index enforces a 1:1 mapping for every linked external subject while leaving
-- arbitrary local accounts unaffected.

ALTER TABLE users ADD COLUMN oidc_issuer TEXT;
ALTER TABLE users ADD COLUMN oidc_subject TEXT;

CREATE UNIQUE INDEX users_oidc_identity
    ON users(oidc_issuer, oidc_subject)
    WHERE oidc_issuer IS NOT NULL AND oidc_subject IS NOT NULL;
