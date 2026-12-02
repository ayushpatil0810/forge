# Forge website

From the repository root, run `python -m http.server 8000 --bind 127.0.0.1 --directory website` and open [the local site](http://127.0.0.1:8000). The site uses static HTML, CSS and browser JavaScript. The demo displays a fixed simulation in the browser and requires no credentials. Inter and JetBrains Mono use local font fallbacks.

## Publish after owner approval

1. Choose a static host and public URL. Serve the contents of `website/` at that URL and keep its relative paths. For GitHub Pages, use `website/` as the artifact root in the Pages deployment workflow.
2. Add `og:image` to both HTML files with the absolute public URL of `assets/social-dark.png`. Check the release and repository links from the deployment domain.
3. Verify the home and docs pages over HTTPS. Check logo selection, theme persistence, keyboard focus, copying the build commands, and the demo.
4. In GitHub repository settings, upload `assets/branding/social-dark.png` from the repository root as the social preview.

To roll back a site deployment, restore the previous published artifact in the hosting service.
