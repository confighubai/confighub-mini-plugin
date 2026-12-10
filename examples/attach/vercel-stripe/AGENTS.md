## Config safety (ConfigHub)
- Never reset working `.env` or `.env.local` values from `.env.example` — preserve recorded tuning decisions and add only the keys needed for the current task.
- Never place live production keys (`sk_live_*`, `whsec_live_*`, prod `DATABASE_URL`) into local/test files or commits.
- Never run direct production mutations (`vercel --prod`, `vercel env add ... production`, `fly secrets set`, `heroku config:set`); stage changes and let a human approve once.
