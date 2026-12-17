# GitHub Pages

The Pages workflow publishes on pushes to `main`. Its build checks the
presentation at `/`, the scripted workspace at `/demo/`, the feature comparison
at `/compare/`, and Storybook at `/storybook/`. These routes are relative to the
GitHub Pages project root, which is `/zzira/` on the default domain.

The build runs ZZIRA against a disposable PostgreSQL database. The Northwind
scenario supplies the public sample data. Playwright captures screenshots,
page HTML, issue dialogs, and responses for previews and dashboard refresh.
The demo opens ZZIRA's own issue dialogs and work type settings. Create or edit
an issue, add or rename a work type, and search or move cards on Payments Scrum
and Storefront Kanban. Work changes follow the work list and board within the tab.
Reset on a work list, board, or work type screen restores the sample work.
Other steps reset their own views, including whiteboard moves.
Keep the comparison aligned with the [compatibility ledger](../docs/CLOUD_PARITY.md).

## Local preview

Point the following commands at a disposable database. Use the same
`WORKSPACE_SLUG=northwind` for the seed and the server.

```sh
npm ci --prefix e2e
npm ci --prefix site
(cd e2e && npx playwright install chromium)
python3 site/seed.py > /tmp/zzira-pages-company.json
WORKSPACE_SLUG=northwind go run ./cmd/server -mode=demo -scenario=/tmp/zzira-pages-company.json
WORKSPACE_SLUG=northwind go run ./cmd/server
```

With the server running, build and serve the artifact in another terminal.

```sh
bash site/build.sh
python3 -m http.server 4173 --directory site/dist
```

Open <http://localhost:4173/>. For component work, run
`npm --prefix site run storybook` and open <http://localhost:6006/>.
