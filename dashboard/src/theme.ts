import { ActionIcon, Badge, Button, createTheme, Menu, type MantineColorsTuple } from '@mantine/core';
import controls from './controls.module.css';

// Surfaces and text of the dashboard mocks, lightest (text) to darkest (page background), in Mantine's dark-scheme
// slot order: 0 text, 2-3 muted text, 4 borders, 5 hover, 6 input fill, 7 surfaces/dropdowns, 9 page.
const darkSurfaces: MantineColorsTuple = [
  '#e5e0ee', '#c0bacc', '#aaa5b9', '#8f899f', '#39344f', '#302d42', '#1b1a28', '#12131d', '#0e0f18', '#0a0b13',
];

export const dashboardTheme = createTheme({
  primaryColor: 'violet',
  fontFamily: 'var(--font-family)',
  headings: { fontFamily: 'var(--font-family)' },
  colors: { dark: darkSurfaces },
  defaultRadius: 'md',
  radius: { xs: '4px', sm: '6px', md: '8px', lg: '10px', xl: '12px' },
  components: {
    ActionIcon: ActionIcon.extend({ classNames: { root: controls.root } }),
    Badge: Badge.extend({ classNames: { root: controls.root } }),
    Button: Button.extend({ classNames: { root: controls.root } }),
    // A long menu stops at the window edge and scrolls inside; the page around it does not scroll.
    Menu: Menu.extend({
      defaultProps: { middlewares: { flip: true, shift: true, size: { padding: 8 } } },
      classNames: { dropdown: controls.menuDropdown },
    }),
  },
});
