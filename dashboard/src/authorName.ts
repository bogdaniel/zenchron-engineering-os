/** Agent-authored records carry an "agent:" prefix, delegated ones "delegate:"; people are shown by login. */
export function authorName(by: string) {
  if (by.startsWith('delegate:')) return `${by.slice(9)} (agent, delegated)`;
  return by.startsWith('agent:') ? `AI (${by.slice(6)})` : by;
}
