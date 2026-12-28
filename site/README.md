# Website (www.tubo.click)

This directory is the GitHub Pages site, deployed from `main` by `.github/workflows/pages.yml`.

## Layout

- `index.html` — English landing page. Open directly in a browser; `assets/css/home.css` and `assets/js/home.js` are local. No build, external scripts or network requests needed to render it. The diagram is an illustration, not live telemetry. The quickstart remains readable without JavaScript.
- `docs/` — documentation pages
- `install.sh` — one-line installer (serves release binaries from GitHub Releases)
- `assets/` — CSS, images, JS
- `CNAME` — custom domain `www.tubo.click`

## Source of truth

The website summarizes the product. Canonical technical documentation lives in the
repository's `docs/` directory (architecture, protocol, state, CLI, security,
implementation roadmap, and test acceptance). When behavior changes, update both.

## Landing page checks

- Match default commands to the published release, not unreleased CLI flags. Check the release badge, installer version, bootstrap dates, token handling and links together.
- At desktop and mobile widths, check the diagram’s four states on both routes. Switching to a relay must not change a denial to a success. Test keyboard navigation, copy buttons and the no-JavaScript fallback. Never paste a real invite into the site.
- For the optional Python example, use a free loopback port and stop the fixture after testing. Never serve a working directory for an onboarding demo.

## Notes

- Publishing: push to `main` (paths `site/**` or the workflow file) triggers a Pages build.
- The architecture docs that previously lived in the old prototype website
  (`reference/`, `runbooks/`, `reports/`, `design/`, `comparisons/`) are preserved in the
  private prototype archive repository, superseded by the repository's `docs/` tree.
- Keep `install.sh` in sync with the release asset naming
  (`tubo_<version>_<os>_<arch>.tar.gz` + `SHA256SUMS.txt`).
