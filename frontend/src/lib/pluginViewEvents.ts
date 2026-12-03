export type PluginHostEvent = 'vm.stateChanged' | 'task.updated'
export type PluginHostEventListener = (event: PluginHostEvent, data: unknown) => void

const listeners = new Set<PluginHostEventListener>()

export function publishPluginHostEvent(event: PluginHostEvent, data: unknown): void {
  for (const listener of [...listeners]) listener(event, data)
}

export function subscribePluginHostEvents(listener: PluginHostEventListener): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}
