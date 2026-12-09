# Dashboard theme and controls

The dashboard is styled through one Mantine theme (`dashboard/src/theme.ts`) plus CSS Modules for custom widgets. There is
no Tailwind. Every page draws in the same way in Mock and Live; only the data differs. Shared control styles are theme
variants in `dashboard/src/controls.module.css`, which `theme.ts` attaches to Button, ActionIcon and Badge. Page
stylesheets only size and place those controls through class names the page owns. They never target Mantine's internal
`.mantine-*` classes, and CI rejects any stylesheet that does.

## Feature diagram

```mermaid
flowchart LR
  theme["theme.ts<br/>createTheme: palette, Inter, radius, defaults"] --> provider["MantineProvider (main.tsx)"]
  controls["controls.module.css<br/>variants: surface, quiet, glow, success, confirm, accent<br/>Badge status + data-tone"] -->|classNames.root| theme
  provider --> pages["Pages: Overview, Objectives, Agents, Reviews,<br/>Workspace, Workflows, Reports, Settings/Integrations, Projects"]
  pages -->|variant=..., data-tone=...| mantine["Mantine Button / ActionIcon / Badge"]
  pages -->|"classNames={{ input, label, section, track }}"| fields["Mantine inputs, Progress, Switch, SegmentedControl"]
  pagecss["page stylesheets (*.css)<br/>size via --button-*, --ai-*, --badge-*, --progress-* vars"] --> pages
  ci["CI dashboard job<br/>grep rejects '.mantine-' in src/*.css"] -.guards.-> pagecss
```

## Behavior

- Actions use theme variants: `glow` (primary violet), `success` (run), `confirm` (approve), `accent` (soft violet
  secondary), `surface` (outlined dark), and `quiet` (borderless icon). Disabled coloured actions stay recognisable at
  half opacity.
- Status pills use `variant="status"` with `data-tone` set to success, warning, teal, violet, info, neutral or danger.
  The tone comes from the data, such as a state name, change kind or role, never from the element's position.
- Compact sizes come from Mantine CSS variables on the page's own class, and those controls get no `size` prop.
  Mantine sets `size` variables inline, which a class cannot override.
- Inputs, progress bars, switches and the Mock/Live switch are styled through `classNames` slots, never through
  `.mantine-*` descendant selectors.
- Mock and Live render the same controls with the same variants.

## Verification

- `e2e/*-mock-style.spec.ts` (agents, reviews, workspace, workflows, reports, system) assert the variants, tones and
  compact sizes on each page.
- CI step "Reject overrides of Mantine internal classes" in `.github/workflows/ci.yml` fails if any `dashboard/src`
  stylesheet contains `.mantine-`, and also fails when the scan itself errors (for example a missing `src` path).
- Outstanding: raw pixel font sizes are still common in page stylesheets. A type-scale token and a matching guard are
  not implemented yet.
