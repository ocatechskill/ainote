export type WindowMode = 'pill' | 'note' | 'studio';

export const MODE_ORDER: WindowMode[] = ['pill', 'note', 'studio'];

export const MODE_SIZES: Record<WindowMode, { width: number; height: number }> = {
  pill: { width: 360, height: 72 },
  note: { width: 460, height: 720 },
  studio: { width: 960, height: 680 },
};

export const MODE_LABELS: Record<WindowMode, string> = {
  pill: 'Pill',
  note: 'Floating note',
  studio: 'Studio',
};
