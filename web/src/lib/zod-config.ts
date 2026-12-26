import { z } from 'zod'

// The server sends a strict `script-src 'self'` CSP without 'unsafe-eval'.
// Zod otherwise probes `Function("")` while constructing object schemas, and
// Chrome reports the caught probe as a CSP violation even though it does not
// break runtime behavior. Disable Zod's JIT before any schema is created.
z.config({ jitless: true })
