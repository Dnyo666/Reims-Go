// Single source of truth for UI Contract v2 (docs/plugin-architecture.md §5.1, §6.3).
// Renaming or removing any stable entry here is a uiApi major bump.
//
// Every entry is either stable or experimental. Stable entries must be emitted
// by the host (scripts/check-ui-contract.mjs fails the build otherwise) and are
// covered by the compatibility promise. Experimental entries are part of the
// published shape so plugins can be written against it, but the host does not
// render them yet: `plugin doctor` warns, and they carry no compatibility
// promise until promoted. Promote an entry by moving it into the stable list
// in the same change that renders it. The Go side mirrors slots, layout
// options, icon names and view locations in internal/plugin/contract.go, and a
// Go test keeps both in step.

export const UI_API_VERSION = '2.0.0' as const

export const UI_CONTRACT_PARTS = [
  'rg-p-shell',
  'rg-p-titlebar',
  'rg-p-brand',
  'rg-p-workspace',
  'rg-p-sidebar',
  'rg-p-sidebar-head',
  'rg-p-nav',
  'rg-p-main',
  'rg-p-vm-page',
  'rg-p-vm-header',
  'rg-p-vm-preview',
  'rg-p-vm-summary',
  'rg-p-statusbar',
  'rg-p-logpanel',
  'rg-p-settings',
  'rg-p-empty',
] as const

export type UIContractPart = (typeof UI_CONTRACT_PARTS)[number]

export const UI_CONTRACT_STATE_ATTRS = [
  'data-theme',
  'data-motion',
  'data-locale',
  'data-view',
  'data-vm-state',
  'data-busy',
  'data-has-error',
  'data-sidebar-collapsed',
  'data-safe-mode',
] as const

export const UI_CONTRACT_SLOTS = [
  'sidebar.footer',
  'statusbar.right',
  'vm.toolbar',
  'vm.card',
  'settings.plugin',
  'vm.preview.tl',
  'vm.preview.tr',
  'vm.preview.bl',
  'vm.preview.br',
  'empty.state',
] as const

export type UIContractSlot = (typeof UI_CONTRACT_SLOTS)[number]

export const UI_CONTRACT_TOKENS = [
  '--font-sans', '--font-cjk', '--font-mono',
  '--body-lh', '--heading-tracking',
  '--fs-11', '--fs-12', '--fs-13', '--fs-14', '--fs-15', '--fs-16', '--fs-20', '--fs-24',
  '--fw-regular', '--fw-medium', '--fw-strong',
  '--sp-1', '--sp-2', '--sp-3', '--sp-4', '--sp-5', '--sp-6', '--sp-8',
  '--r-sm', '--r-md', '--r-lg', '--r-xl',
  '--surface-0', '--surface-canvas', '--surface-sidebar-rail', '--surface-sidebar',
  '--surface-sidebar-border', '--surface-sidebar-shadow', '--surface-chrome',
  '--surface-statusbar', '--surface-1', '--surface-card-elevated', '--surface-2',
  '--surface-input', '--surface-hover', '--surface-active',
  '--border', '--border-strong', '--highlight-top', '--scrim',
  '--shadow-btn', '--shadow-card', '--shadow-overlay',
  '--blur-chrome', '--blur-overlay',
  '--text', '--text-2', '--text-3', '--text-code',
  '--accent', '--accent-hover', '--accent-text', '--accent-soft', '--accent-soft-text', '--focus-ring',
  '--status-running', '--status-busy', '--status-error', '--status-idle',
  '--ok-soft', '--ok-text', '--warn-soft', '--warn-text',
  '--danger', '--danger-soft', '--danger-border', '--danger-text',
  '--notice-soft', '--notice-border', '--seg-thumb',
  '--ease-out', '--ease-in-out', '--ease-spring',
  '--dur-press', '--dur-fast', '--dur', '--dur-modal', '--dur-toast',
  '--titlebar-h', '--logbar-h', '--sidebar-w', '--page-max',
] as const

export const UI_CONTRACT = {
  uiApi: UI_API_VERSION,
  parts: [...UI_CONTRACT_PARTS],
  stateAttrs: [...UI_CONTRACT_STATE_ATTRS],
  slots: [...UI_CONTRACT_SLOTS],
  tokens: [...UI_CONTRACT_TOKENS],
}
