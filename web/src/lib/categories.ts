import type { Category, CategoryType } from "@/api/types";

export type CategoryOption = { category: Category; held: boolean };

export function categoryOptions(categories: Category[], type: CategoryType, heldId?: string): CategoryOption[] {
  const active = categories.filter((c) => c.type === type && !c.archived).map((category) => ({ category, held: false }));
  const held = categories.find((c) => c.id === heldId && c.type === type && c.archived);
  return held ? [{ category: held, held: true }, ...active] : active;
}
