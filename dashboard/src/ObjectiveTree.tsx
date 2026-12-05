import { useState } from 'react';
import { IconChevronDown, IconChevronRight } from '@tabler/icons-react';
import { workItemKindBadge } from './ObjectiveStructure';
import type { Objective } from './objectivesView';

/** Expandable Objective → Task → Subtask backlog (#624). Items whose parent is filtered out become roots. */
export function ObjectiveTree({ items, selectedID, onSelect }: {
  items: Objective[]; selectedID?: string; onSelect: (item: Objective) => void;
}) {
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const ids = new Set(items.map((item) => item.id));
  const children = (id: string) => items.filter((item) => item.parent_id === id);
  const toggle = (id: string) => setCollapsed((current) => {
    const next = new Set(current);
    if (next.has(id)) next.delete(id); else next.add(id);
    return next;
  });
  const node = (item: Objective, depth: number): React.ReactNode => {
    const kids = depth < 8 ? children(item.id) : [];
    const open = !collapsed.has(item.id);
    return <li key={item.id} role="treeitem" aria-expanded={kids.length ? open : undefined}
      aria-selected={item.id === selectedID}>
      <div className={`objective-tree-row${item.id === selectedID ? ' selected' : ''}`} style={{ paddingLeft: depth * 16 }}>
        {kids.length ? <button type="button" className="objective-tree-toggle" onClick={() => toggle(item.id)}
          aria-label={`${open ? 'Collapse' : 'Expand'} ${item.title}`}>
          {open ? <IconChevronDown size={12} aria-hidden="true" /> : <IconChevronRight size={12} aria-hidden="true" />}
        </button> : <span className="objective-tree-toggle" />}
        <button type="button" className="objective-structure-link" onClick={() => onSelect(item)}>
          {workItemKindBadge(item.kind)}<span>{item.title}</span></button>
        <small>{item.status.replace('_', ' ')}{item.depends_on.length > 0 && ` · depends on ${item.depends_on.length}`}</small>
      </div>
      {kids.length > 0 && open && <ul role="group">{kids.map((kid) => node(kid, depth + 1))}</ul>}
    </li>;
  };
  const roots = items.filter((item) => !item.parent_id || !ids.has(item.parent_id));
  if (!roots.length) return <div className="objective-view-empty">No objectives match these filters.</div>;
  return <ul className="objective-tree" role="tree" aria-label="Objective backlog">{roots.map((item) => node(item, 0))}</ul>;
}
