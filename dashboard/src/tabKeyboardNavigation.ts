import type { KeyboardEvent } from 'react';

export function navigateTabList<T extends string>(
  event: KeyboardEvent<HTMLButtonElement>,
  values: readonly T[],
  select: (value: T) => void,
) {
  const tabs = Array.from(event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="tab"]') ?? []);
  if (tabs.length !== values.length) return;

  const currentIndex = tabs.indexOf(event.currentTarget);
  if (currentIndex < 0) return;

  let nextIndex: number;
  switch (event.key) {
    case 'ArrowRight': nextIndex = (currentIndex + 1) % tabs.length; break;
    case 'ArrowLeft': nextIndex = (currentIndex - 1 + tabs.length) % tabs.length; break;
    case 'Home': nextIndex = 0; break;
    case 'End': nextIndex = tabs.length - 1; break;
    default: return;
  }

  event.preventDefault();
  tabs[nextIndex].focus();
  select(values[nextIndex]);
}
