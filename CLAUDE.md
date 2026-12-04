<!-- ingot-ui:start -->
## UI: Ingot UI (loopo system)

This project's UI is built with the Ingot UI design system, served by the `ingotui` MCP server. Full rules: [INGOT.md](INGOT.md).

- Build every screen from Ingot components or the restyled primitives in `web/src/components/ui/`. Before writing a new component, call `search_components`; add what you need with `add_components`, or start a page with `scaffold_screen`.
- Colours, radii and shadows come only from the `--fu-*` tokens (`web/src/styles/ingot/loopo.css`) through Tailwind utilities or the semantic names in `web/src/index.css`. Never write raw hex, rgb() or Tailwind palette colours, and never raw radii (`rounded-lg`).
- Charts: use `get_chart` and the Ingot chart components. No recharts or chart.js.
- Icons: `<Icon name=… />` from the Ingot icon set, or `search_icons`. Every icon must depict its label.
- Before you finish any UI change, run `audit_ui` on each file you touched and fix every finding.
- Missing a component? Use `send_feedback` instead of inventing one with custom styles.

Docs: https://ingotui.com/mcp
<!-- ingot-ui:end -->
