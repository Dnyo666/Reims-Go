import type { VMKeymapPreset, VMKeymapStatus, VMKeymapUpdate } from '../types'
import { createVMSettingRequests } from './vmSettingRequests'

type KeymapAPI = {
  GetVMKeymap(name: string): Promise<VMKeymapStatus>
  SetVMKeymap(name: string, request: VMKeymapUpdate): Promise<VMKeymapStatus>
}

export type KeymapState = { keymap: VMKeymapStatus | null; error: string; busy: boolean }

type KeymapRequest = Required<VMKeymapUpdate>

export function keymapUpdate(current: VMKeymapStatus, changes: Partial<KeymapRequest>): KeymapRequest {
  const preset = changes.preset ?? current.preset
  const bindings = preset === current.preset || (preset === 'custom' && current.preset !== 'off')
    ? current.bindings
    : {}
  return {
    preset,
    bindings: changes.bindings ? { ...bindings, ...changes.bindings } : bindings,
    capture_host_shortcuts: changes.capture_host_shortcuts ?? current.capture_host_shortcuts,
  }
}

export function keymapPresetUpdate(current: VMKeymapStatus, preset: VMKeymapPreset): KeymapRequest | undefined {
  if (preset === current.preset) return undefined
  return keymapUpdate(current, { preset })
}

export function createKeymapRequests(api: KeymapAPI, activeVM: () => string, update: (patch: Partial<KeymapState>) => void) {
  const requests = createVMSettingRequests<VMKeymapStatus>(activeVM, ({ value, ...patch }) => {
    update(value === undefined ? patch : { ...patch, keymap: value })
  })

  return {
    initial(name: string): KeymapState {
      return { keymap: null, error: '', busy: requests.isWriting(name) }
    },
    watch(name: string) {
      return requests.watch(name, () => api.GetVMKeymap(name))
    },
    write(name: string, request: VMKeymapUpdate) {
      return requests.write(name, () => api.SetVMKeymap(name, request))
    },
  }
}
