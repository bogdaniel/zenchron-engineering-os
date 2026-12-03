import type { KeyboardEvent } from 'react';

export function navigateTabList<T extends string>(
  event: KeyboardEvent<HTMLButtonElement>,
  values: readonly T[],
  select: (value: T) => void,
) {
  const tabs = Array.from(event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="tab"]') ?? []);
  if (tabs.length !== values.length) return;

  const enabledIndices = tabs.flatMap((tab, index) => tab.disabled ? [] : [index]);
  const currentIndex = enabledIndices.indexOf(tabs.indexOf(event.currentTarget));
  if (currentIndex < 0) return;

  let nextIndex: number;
  switch (event.key) {
    case 'ArrowRight': nextIndex = (currentIndex + 1) % enabledIndices.length; break;
    case 'ArrowLeft': nextIndex = (currentIndex - 1 + enabledIndices.length) % enabledIndices.length; break;
    case 'Home': nextIndex = 0; break;
    case 'End': nextIndex = enabledIndices.length - 1; break;
    default: return;
  }

  event.preventDefault();
  const targetIndex = enabledIndices[nextIndex];
  tabs[targetIndex].focus();
  select(values[targetIndex]);
}
