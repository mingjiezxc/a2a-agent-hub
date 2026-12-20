# Security policy

Report vulnerabilities privately via GitHub **Security → Report a vulnerability**
(private advisory). Do not open a public issue with secrets, tokens, or exploit
details.

## Operator notes

- Keep `APP_ENCRYPTION_KEY` in a 0600 env file; never commit it.
- Keep `AUTH_DEV_LOGIN=0` in production.
- Rotate Lark app secrets and any PAT that may have leaked. PATs are shown only
  once and can be revoked from the console.
- Put the service behind TLS at a TLS-terminating reverse proxy (e.g. Nginx or Caddy).
- Back up PostgreSQL; the encryption key is required to read encrypted columns
  after a restore.
