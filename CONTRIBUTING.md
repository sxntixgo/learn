# Contributing

Bug reports, fixes and small, focused features are welcome. For anything large, open an issue first.

- Keep a pull request to one change, and add or update tests with every change in behaviour.
- Run `npm run lint && npm run typecheck && npm test`, and `npm run test:contract` with a throwaway database (see the README) before you push.
- Prefer a test against the real server, database or browser over a mock.
- Don't add a dependency for something the standard library or the platform does.
- `daylight` folders hold a design shared by several apps: fix it in all of them or in none.
- Never commit passwords, tokens, `.env` files or real people's data.

By contributing you agree that your work is released under the [MIT license](LICENSE).
