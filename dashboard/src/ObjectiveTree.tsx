import { useRef, useState } from 'react';
import type { KeyboardEvent } from 'react';
import { IconChevronDown, IconChevronRight } from '@tabler/icons-react';
import { workItemKindBadge } from './ObjectiveStructure';
import type { Objective } from './objectivesView';

type VisibleNode = { item: Objective; parentID: string; expandable: boolean; open: boolean };

/**
 * Expandable Objective → Task → Subtask backlog (#624). Items whose parent is filtered out become roots. Follows the
 * WAI-ARIA tree pattern: one tab stop, arrows move and expand or collapse, Home and End jump, Enter or Space selects.
 */
export function ObjectiveTree({ items, selectedID, onSelect }: {
  items: Objective[]; selectedID?: string; onSelect: (item: Objective) => void;
}) {
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [focusedID, setFocusedID] = useState('');
  const rows = useRef(new Map<string, HTMLLIElement>());
  const ids = new Set(items.map((item) => item.id));
  const children = (id: string) => items.filter((item) => item.parent_id === id);
  const setOpen = (id: string, open: boolean) => setCollapsed((current) => {
    const next = new Set(current);
    if (open) next.delete(id); else next.add(id);
    return next;
  });
  const roots = items.filter((item) => !item.parent_id || !ids.has(item.parent_id));
  const visible: VisibleNode[] = [];
  const walk = (item: Objective, parentID: string, depth: number) => {
    const kids = depth < 8 ? children(item.id) : [];
    const open = !collapsed.has(item.id);
    visible.push({ item, parentID, expandable: kids.length > 0, open });
    if (open) kids.forEach((kid) => walk(kid, item.id, depth + 1));
  };
  roots.forEach((root) => walk(root, '', 0));
  const current = visible.find((node) => node.item.id === focusedID)
    ?? visible.find((node) => node.item.id === selectedID) ?? visible[0];
  const focus = (id: string | undefined) => {
    if (!id) return;
    setFocusedID(id);
    rows.current.get(id)?.focus();
  };

  function onKeyDown(event: KeyboardEvent<HTMLUListElement>) {
    // Keys pressed on an inner button keep the button's own behavior.
    if (!current || (event.target as HTMLElement).getAttribute('role') !== 'treeitem') return;
    const index = visible.indexOf(current);
    const actions: Record<string, () => void> = {
      ArrowDown: () => focus(visible[index + 1]?.item.id),
      ArrowUp: () => focus(visible[index - 1]?.item.id),
      Home: () => focus(visible[0]?.item.id),
      End: () => focus(visible.at(-1)?.item.id),
      ArrowRight: () => {
        if (current.expandable && !current.open) setOpen(current.item.id, true);
        else if (current.expandable) focus(visible[index + 1]?.item.id);
      },
      ArrowLeft: () => {
        if (current.expandable && current.open) setOpen(current.item.id, false);
        else focus(current.parentID);
      },
      Enter: () => onSelect(current.item),
      ' ': () => onSelect(current.item),
    };
    const action = actions[event.key];
    if (!action) return;
    event.preventDefault();
    action();
  }

  const node = (item: Objective, depth: number): React.ReactNode => {
    const kids = depth < 8 ? children(item.id) : [];
    const open = !collapsed.has(item.id);
    return <li key={item.id} role="treeitem" aria-expanded={kids.length ? open : undefined}
      aria-selected={item.id === selectedID} aria-level={depth + 1} tabIndex={current?.item.id === item.id ? 0 : -1}
      ref={(element) => { if (element) rows.current.set(item.id, element); else rows.current.delete(item.id); }}
      onFocus={(event) => { if (event.target === event.currentTarget) setFocusedID(item.id); }}>
      <div className={`objective-tree-row${item.id === selectedID ? ' selected' : ''}`} style={{ paddingLeft: depth * 16 }}>
        {kids.length ? <button type="button" tabIndex={-1} className="objective-tree-toggle" onClick={() => setOpen(item.id, !open)}
          aria-label={`${open ? 'Collapse' : 'Expand'} ${item.title}`}>
          {open ? <IconChevronDown size={12} aria-hidden="true" /> : <IconChevronRight size={12} aria-hidden="true" />}
        </button> : <span className="objective-tree-toggle" />}
        <button type="button" tabIndex={-1} className="objective-structure-link" onClick={() => onSelect(item)}>
          {workItemKindBadge(item.kind)}<span>{item.title}</span></button>
        <small>{item.status.replace('_', ' ')}{item.depends_on.length > 0 && ` · depends on ${item.depends_on.length}`}</small>
      </div>
      {kids.length > 0 && open && <ul role="group">{kids.map((kid) => node(kid, depth + 1))}</ul>}
    </li>;
  };
  if (!roots.length) return <div className="objective-view-empty">No objectives match these filters.</div>;
  return <ul className="objective-tree" role="tree" aria-label="Objective backlog" onKeyDown={onKeyDown}>
    {roots.map((item) => node(item, 0))}</ul>;
}
