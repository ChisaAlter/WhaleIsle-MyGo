// Shared zero-dependency accessibility primitives for OpenUI v1 components.
import React, { createContext, useContext, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';

export const FOCUSABLE_SELECTOR =
  'button:not([disabled]), [href], input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';

export const INTERACTIVE_SELECTOR =
  'button, a[href], input:not([type="hidden"]), select, textarea, summary, [contenteditable="true"], [role="button"], [role="link"]';

function isElementVisible(element: HTMLElement): boolean {
  if (element.hidden || element.closest('[hidden], [inert]')) return false;
  if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
    const style = window.getComputedStyle(element);
    if (style.display === 'none' || style.visibility === 'hidden') return false;
  }
  return true;
}

export function getTabbableElements(root: ParentNode): HTMLElement[] {
  const candidates = Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR));
  return candidates.filter((element) => {
    if (element.tabIndex < 0) return false;
    if ((element as HTMLButtonElement).disabled) return false;
    return isElementVisible(element);
  });
}

export function getAdjacentTabbable(
  anchor: HTMLElement,
  direction: 1 | -1,
  excludeRoot?: HTMLElement | null,
): HTMLElement | null {
  if (typeof document === 'undefined') return null;
  const all = getTabbableElements(document).filter((el) => !excludeRoot || !excludeRoot.contains(el));
  const index = all.indexOf(anchor);
  if (index === -1) return null;
  const nextIndex = index + direction;
  return nextIndex >= 0 && nextIndex < all.length ? all[nextIndex] : null;
}

export function extractAccessibleText(root: HTMLElement | null): string {
  if (!root) return '';
  const parts: string[] = [];
  const walk = (node: Node) => {
    if (node.nodeType === Node.TEXT_NODE) {
      const value = node.textContent?.trim();
      if (value) parts.push(value);
      return;
    }
    if (node instanceof HTMLElement) {
      if (node.hidden || node.getAttribute('aria-hidden') === 'true') return;
      if (node !== root && node.matches(INTERACTIVE_SELECTOR)) return;
      for (const child of Array.from(node.childNodes)) walk(child);
    }
  };
  walk(root);
  const nonInteractive = parts.join(' ').trim();
  if (nonInteractive) return nonInteractive;
  return (root.innerText || root.textContent || '').trim();
}

type LabelEntry = {
  kind: 'label';
  id: string;
  element: HTMLElement;
  currentFor: string | undefined;
  setHtmlFor: (controlId: string | undefined) => void;
};

type ControlEntry = {
  kind: 'control';
  id: string;
  element: HTMLElement;
  hasExplicitLabel: boolean;
  currentLabelledBy: string | undefined;
  setLabelledBy: (labelId: string | undefined) => void;
};

type RegistryEntry = LabelEntry | ControlEntry;

type FieldLabelRegistry = {
  registerLabel: (entry: LabelEntry) => () => void;
  registerControl: (entry: ControlEntry) => () => void;
};

export const FieldLabelContext = createContext<FieldLabelRegistry | null>(null);

function compareDocumentOrder(a: HTMLElement, b: HTMLElement): number {
  if (a === b) return 0;
  const pos = a.compareDocumentPosition(b);
  if (pos & Node.DOCUMENT_POSITION_FOLLOWING) return -1;
  if (pos & Node.DOCUMENT_POSITION_PRECEDING) return 1;
  return 0;
}

function canPairLabelWithControl(labelEl: HTMLElement, controlEl: HTMLElement): boolean {
  const controlContainer = controlEl.closest<HTMLElement>('.oui-field') ?? controlEl;
  if (labelEl.parentElement && labelEl.parentElement === controlContainer.parentElement) {
    return true;
  }
  const nextSibling = labelEl.nextElementSibling;
  if (nextSibling && nextSibling.contains(controlContainer)) {
    return true;
  }
  return false;
}

export function FieldLabelProvider({ children }: { children: ReactNode }) {
  const labelsRef = useRef<Set<LabelEntry>>(new Set());
  const controlsRef = useRef<Set<ControlEntry>>(new Set());

  const registry = useMemo<FieldLabelRegistry>(() => {
    const sync = () => {
      const entries: RegistryEntry[] = [
        ...Array.from(labelsRef.current),
        ...Array.from(controlsRef.current),
      ].filter((entry) => entry.element.isConnected);

      entries.sort((a, b) => compareDocumentOrder(a.element, b.element));

      const nextFor = new Map<LabelEntry, string | undefined>();
      const nextLabelledBy = new Map<ControlEntry, string | undefined>();
      for (const label of labelsRef.current) nextFor.set(label, undefined);
      for (const control of controlsRef.current) nextLabelledBy.set(control, undefined);

      let pendingLabel: LabelEntry | null = null;
      for (const entry of entries) {
        if (entry.kind === 'label') {
          pendingLabel = entry;
          continue;
        }
        if (entry.hasExplicitLabel) {
          // An explicitly labeled control breaks any preceding pending label chain.
          pendingLabel = null;
          continue;
        }
        if (pendingLabel && canPairLabelWithControl(pendingLabel.element, entry.element)) {
          nextFor.set(pendingLabel, entry.id);
          nextLabelledBy.set(entry, pendingLabel.id);
          pendingLabel = null;
        }
      }

      for (const [label, targetId] of nextFor) {
        if (label.currentFor !== targetId) {
          label.currentFor = targetId;
          label.setHtmlFor(targetId);
        }
      }
      for (const [control, labelId] of nextLabelledBy) {
        if (control.currentLabelledBy !== labelId) {
          control.currentLabelledBy = labelId;
          control.setLabelledBy(labelId);
        }
      }
    };

    return {
      registerLabel(entry) {
        labelsRef.current.add(entry);
        sync();
        return () => {
          labelsRef.current.delete(entry);
          sync();
        };
      },
      registerControl(entry) {
        controlsRef.current.add(entry);
        sync();
        return () => {
          controlsRef.current.delete(entry);
          sync();
        };
      },
    };
  }, []);

  return <FieldLabelContext.Provider value={registry}>{children}</FieldLabelContext.Provider>;
}

export function useStandaloneLabel() {
  const id = useId();
  const registry = useContext(FieldLabelContext);
  const ref = useRef<HTMLElement>(null);
  const [htmlFor, setHtmlFor] = useState<string | undefined>(undefined);

  useLayoutEffect(() => {
    if (!registry || !ref.current) return;
    const entry: LabelEntry = {
      kind: 'label',
      id,
      element: ref.current,
      currentFor: htmlFor,
      setHtmlFor,
    };
    return registry.registerLabel(entry);
  }, [registry, id]);

  return { id, ref, htmlFor };
}

export function useFieldLabelAssociation(controlId: string, hasExplicitLabel: boolean) {
  const registry = useContext(FieldLabelContext);
  const ref = useRef<HTMLDivElement>(null);
  const [labelledBy, setLabelledBy] = useState<string | undefined>(undefined);

  useLayoutEffect(() => {
    if (!registry || !ref.current) {
      setLabelledBy(undefined);
      return;
    }
    const entry: ControlEntry = {
      kind: 'control',
      id: controlId,
      element: ref.current,
      hasExplicitLabel,
      currentLabelledBy: hasExplicitLabel ? undefined : labelledBy,
      setLabelledBy,
    };
    return registry.registerControl(entry);
  }, [registry, controlId, hasExplicitLabel]);

  return { fieldRef: ref, labelledBy: hasExplicitLabel ? undefined : labelledBy };
}
