'use client';

import { useSidebar } from 'fumadocs-ui/layouts/docs/slots/sidebar';
import { useEffect, useRef } from 'react';

// Escape closes the mobile sidebar drawer, as it closes every other overlay
// on the site. The Fumadocs drawer closes on an overlay click or a route
// change alone. When the focus was in the drawer, it goes back to the
// element that had it when the drawer opened, which is the menu button.
// A dialog that is open over the drawer, such as search, keeps its own
// Escape.
export function DrawerEscape() {
  const { open, setOpen, mode } = useSidebar();
  const opener = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (!open || mode !== 'drawer') return;
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      if (event.target instanceof Element && event.target.closest('[role="dialog"]')) return;
      if (document.querySelector('[role="dialog"][data-open]')) return;
      const drawer = document.getElementById('nd-sidebar-mobile');
      const focusInDrawer = drawer?.contains(document.activeElement) ?? false;
      setOpen(false);
      if (focusInDrawer || document.activeElement === document.body) opener.current?.focus();
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [open, mode, setOpen]);

  return null;
}
