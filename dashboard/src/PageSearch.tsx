import { Input } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { Spotlight, spotlight, type SpotlightActionData } from '@mantine/spotlight';
import { IconSearch } from '@tabler/icons-react';
import '@mantine/spotlight/styles.css';

const searchablePages = [
  ['Overview', 'overview'], ['Objectives', 'objectives'], ['Workflows', 'workflows'], ['Agents', 'agents'],
  ['Projects', 'projects'], ['Product Workspace', 'workspace'], ['Reviews', 'reviews'], ['Integrations', 'integrations'],
  ['Reports', 'reports'], ['Settings', 'settings'],
] as const;

/**
 * The header field from the mock opens a Spotlight page search; ⌘K / Ctrl+K opens it from anywhere, including the
 * phone layout where the header field is hidden.
 */
export function PageSearch({ onNavigate }: { onNavigate: (href: string) => void }) {
  // Matches the compact header breakpoint in style.css, where the field is too narrow for the mock's insets.
  const isCompactHeader = useMediaQuery('(max-width: 1150px)');
  const actions: SpotlightActionData[] = searchablePages.map(([label, page]) => ({
    id: page, label, onClick: () => onNavigate(`#${page}`),
  }));
  return <>
    <Input component="button" type="button" className="search-box" classNames={{ input: 'search-box-input' }} pointer
      leftSection={<IconSearch size={17} aria-hidden="true" />} leftSectionWidth={isCompactHeader ? undefined : 46}
      rightSection={isCompactHeader ? undefined : <kbd aria-hidden="true">⌘ K</kbd>} rightSectionWidth={64}
      aria-label="Search pages" aria-haspopup="dialog" aria-keyshortcuts="Meta+K Control+K" onClick={spotlight.open}>
      <span className="search-box-placeholder">Search Zenchron…</span>
    </Input>
    <Spotlight actions={actions} nothingFound="No pages match your search."
      searchProps={{ leftSection: <IconSearch size={18} aria-hidden="true" />, placeholder: 'Search pages…',
        'aria-label': 'Search pages' }} />
  </>;
}
