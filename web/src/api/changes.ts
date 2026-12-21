// Tracks which conversation ids changed recently so queue rows can flash.
const changed = new Map<string, number>();
let version = 0;
const listeners = new Set<() => void>();

export function markChanged(id: string, at = Date.now()): void {
  changed.set(id, at);
  version += 1;
  listeners.forEach((l) => l());
}
export function changedAt(id: string): number | undefined {
  return changed.get(id);
}
export function subscribeChanges(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}
export function changesVersion(): number {
  return version;
}
