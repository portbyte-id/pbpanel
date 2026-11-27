# UI: Ingot UI (loopo system)

This project's UI is built with the Ingot UI design system, served by the `ingotui` MCP server.

- Build every screen from Ingot components or the restyled primitives in `web/src/components/ui/`. Before writing a new component, call `search_components`; add what you need with `add_components`, or start a page with `scaffold_screen`.
- Colours, radii and shadows come only from the `--fu-*` tokens (`web/src/styles/ingot/loopo.css`) through Tailwind utilities (`bg-fu-surface`, `text-fu-ink`, `border-fu-line`, `rounded-fu-lg`) or the semantic names in `web/src/index.css` (`bg-card`, `text-muted-foreground`, `border-border`), which point at the tokens. Never write raw hex, rgb() or Tailwind palette colours (`bg-blue-500`), and never raw radii (`rounded-lg`).
- Charts: use `get_chart` and the Ingot chart components. No recharts or chart.js, no plain single-series bar or smooth line.
- Icons: `<Icon name=… />` from the Ingot icon set, or `search_icons`. Every icon must depict its label. No decorative dots before labels or as bullets.
- Before you finish any UI change, run `audit_ui` on each file you touched and fix every finding.
- Missing a component? Use `send_feedback` instead of inventing one with custom styles.

Docs: https://ingotui.com/mcp
