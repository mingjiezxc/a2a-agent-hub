# Security policy

Report vulnerabilities privately to the deployment owner. Do not open a public
issue with secrets, tokens, or exploit details.

## Operator notes

- Keep `APP_ENCRYPTION_KEY` in a 0600 env file or `genc`; never commit it.
- Keep `AUTH_DEV_LOGIN=0` in production.
- Rotate Lark app secrets and any PAT that may have leaked. PATs are shown only
  once and can be revoked from the console.
- Put the service behind TLS; the bundled Nginx vhost terminates HTTPS.
- Back up the SQLite volume; the encryption key is required to read encrypted
  columns after a restore.
