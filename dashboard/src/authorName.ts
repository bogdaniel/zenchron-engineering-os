/** Agent-authored records carry an "agent:" prefix; people are shown by login. */
export function authorName(by: string) {
  return by.startsWith('agent:') ? `AI (${by.slice(6)})` : by;
}
