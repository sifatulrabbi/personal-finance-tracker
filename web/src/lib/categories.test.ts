import { expect, test } from "bun:test";
import type { Category } from "@/api/types";
import { categoryOptions } from "./categories";

const others: Category = { id: "others-expense", name: "Others", type: "expense", version: 1, archived: false };
const food: Category = { id: "food", name: "Food", type: "expense", version: 2, archived: true };
const rent: Category = { id: "rent", name: "Rent", type: "expense", version: 1, archived: false };
const salary: Category = { id: "salary", name: "Salary", type: "income", version: 1, archived: false };
const all = [food, others, rent, salary];

test("a new record is offered only the active categories of its type", () => {
  expect(categoryOptions(all, "expense")).toEqual([
    { category: others, held: false },
    { category: rent, held: false },
  ]);
  expect(categoryOptions(all, "income")).toEqual([{ category: salary, held: false }]);
});

test("a record already in an archived category keeps it first, marked as held", () => {
  expect(categoryOptions(all, "expense", "food")).toEqual([
    { category: food, held: true },
    { category: others, held: false },
    { category: rent, held: false },
  ]);
});

test("an active held category is not listed twice", () => {
  expect(categoryOptions(all, "expense", "rent")).toEqual([
    { category: others, held: false },
    { category: rent, held: false },
  ]);
  expect(categoryOptions(all, "income", "food")).toEqual([{ category: salary, held: false }]);
});
