# CSS Architecture Migration Plan

## Goal
Replace monolithic `style.css` with modular CSS architecture using modern tokens, removing ~11K lines of dead code.

## Current State
- **Active**: `style.css` (~1000 lines) - loaded directly in HTML
- **Dead**: 11 modular files (~11K lines) - not imported anywhere

## Token System Decision
**Use `tokens.css` naming** (more systematic, BEM-like):
- `--color-bg-primary` not `--bg-primary`
- `--space-4` not `--spacing-md`
- `--radius-md` not hardcoded values
- `--transition-normal` not hardcoded values

## Migration Strategy: Incremental

### Phase 1: Foundation (Low Risk)
1. **Update `style.css`** → pure import file importing all modular files
2. **Update `tokens.css`** → add any missing tokens from `style.css`
3. **Update `reset.css`** → ensure it covers all reset needs
4. **Test**: Build + all tests pass

### Phase 2: Components (Medium Risk)
5. **Port `buttons.css`** → replace button styles in `style.css`
6. **Port `modals.css`** → replace modal styles
7. **Port `inputs.css`** → replace input/message input styles
8. **Port `toast.css`** → replace toast styles
9. **Test** after each component

### Phase 3: Layout & Patterns (Medium Risk)
10. **Port `layout.css`** → replace app-shell, sidebar, header, compose, timeline
11. **Port `patterns/*.css`** → channel-list, composer, message, settings, sidebar
12. **Test** after each pattern

### Phase 4: Polish (Low Risk)
13. **Port `accessibility.css`** → focus, reduced motion, high contrast
14. **Audit `utilities.css`** → keep only used utilities, delete rest
15. **Delete `style.css`** → update HTML to load new entry point
16. **Final test** → all CI checks pass

## Missing Styles Audit (style.css → modular files)

| style.css Section | Target Modular File | Status |
|-------------------|---------------------|--------|
| Modal styles | `components/modals.css` | ⬜ Needs porting |
| Button variants (.btn, .btn-primary, .btn-sm) | `components/buttons.css` | ⬜ Needs porting |
| App container/shell | `layout.css` | ⬜ Needs porting |
| Mobile header | `layout.css` | ⬜ Needs porting |
| Sidebar/drawer | `layout.css` + `patterns/sidebar.css` | ⬜ Needs porting |
| User info | `patterns/sidebar.css` | ⬜ Needs porting |
| Channels list | `patterns/channel-list.css` | ⬜ Needs porting |
| Stats section | `patterns/sidebar.css` | ⬜ Needs porting |
| Main content | `layout.css` | ⬜ Needs porting |
| Channel header | `patterns/sidebar.css` | ⬜ Needs porting |
| Compose area | `patterns/composer.css` | ⬜ Needs porting |
| Message styles | `patterns/message.css` | ⬜ Needs porting |
| Toast | `components/toast.css` | ⬜ Needs porting |
| Desktop/responsive | `layout.css` | ⬜ Needs porting |
| Settings modal | `components/modals.css` + `patterns/settings.css` | ⬜ Needs porting |
| Settings tabs | `patterns/settings.css` | ⬜ Needs porting |
| Theme toggle | `components/buttons.css` | ⬜ Needs porting |
| Load more button | `components/buttons.css` | ⬜ Needs porting |
| Settings appearance | `patterns/settings.css` | ⬜ Needs porting |
| Settings fixed section | `patterns/settings.css` | ⬜ Needs porting |

## Testing Checklist (after each step)
- [ ] `npm run build` - CSS compiles without errors
- [ ] `npm run lint` - Stylelint passes
- [ ] `npm run test` - Playwright accessibility + message tests pass
- [ ] `npm run test:visual-regression` - Visual regression tests pass
- [ ] `go test ./...` - Go tests still pass
- [ ] `go test -race ./...` - Race detector passes

## Branch
`feature/ui-css-simplification`

## Success Criteria
- [ ] Only modular CSS files remain (no monolithic style.css)
- [ ] Total CSS lines reduced by ~60% (from ~12K to ~5K)
- [ ] All CI checks pass
- [ ] No visual regressions
- [ ] Modern CSS features used (container queries, :has(), color-mix, logical properties)