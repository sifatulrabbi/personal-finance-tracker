import { useRef, useState } from "react";
import { cn } from "cn";
import { errorMessage } from "@/api/errors";
import { mutationKey, type MutationKey } from "@/api/idempotency";
import type { Category } from "@/api/types";
import { useWrites } from "@/cache/writes";
import { categoryOptions } from "@/lib/categories";
import { Archive, ArchiveRestore, Pencil, Plus } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { notifySaved } from "@/components/feedback";
import { List, Section } from "@/components/layout";
import {
  Choice,
  TextField,
  ErrorMessage,
  SaveForm,
} from "@/components/forms";

export function CategoryChoice({
  categories,
  type,
  initial,
  onEditingChange,
}: {
  categories: Category[];
  type: Category["type"];
  initial?: string;
  onEditingChange: (editing: boolean) => void;
}) {
  const writes = useWrites();
  const [selected, setSelected] = useState(initial || `others-${type}`);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const key = useRef<MutationKey | undefined>(undefined);
  const inFlight = useRef(false);
  // The created category arrives through the categories cache, so it is listed here too.
  const options = categoryOptions(categories, type, initial);
  function toggle(open: boolean) {
    setEditing(open);
    onEditingChange(open);
    setError("");
  }
  async function create() {
    if (inFlight.current || !name.trim()) return;
    inFlight.current = true;
    setBusy(true);
    setError("");
    const body = { name, type };
    key.current = mutationKey(key.current, "category", body);
    try {
      const category = await writes.createCategory(body, { key: key.current.key });
      // A new name typed later is a new request, not a replay of this one.
      key.current = undefined;
      setSelected(category.id);
      setName("");
      toggle(false);
    } catch (problem) {
      setError(
        errorMessage(
          problem,
          "Could not create the category. Check for an identical name in this list, or retry.",
        ),
      );
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  return (
    <>
      <Choice
        label="Category"
        name="category_id"
        value={selected}
        onChange={setSelected}
        options={options.map(({ category, held }) => ({
          value: category.id,
          label: held ? `${category.name} (archived)` : category.name,
          disabled: held,
        }))}
      />
      {!editing ? (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="-mt-2 self-start text-primary"
          onClick={() => toggle(true)}
        >
          <Plus data-icon="inline-start" />
          New category
        </Button>
      ) : (
        <>
          <TextField
            label="New category name"
            name="new_category_name"
            value={name}
            maxLength={120}
            onChange={(event) => setName(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                void create();
              }
            }}
          />
          <ErrorMessage error={error} />
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              variant="outline"
              disabled={busy || !name.trim()}
              onClick={() => void create()}
            >
              {busy ? "Creating…" : "Create and select"}
            </Button>
            <Button
              type="button"
              variant="ghost"
              disabled={busy}
              onClick={() => toggle(false)}
            >
              Cancel category
            </Button>
          </div>
        </>
      )}
    </>
  );
}

// A category's name, renamed in place. Its records keep the category, so they show the
// new name too.
function CategoryRow({ category }: { category: Category }) {
  const writes = useWrites();
  const [renaming, setRenaming] = useState(false);
  const [archiving, setArchiving] = useState(false);
  const [archiveError, setArchiveError] = useState("");
  const lastArchive = useRef<MutationKey | undefined>(undefined);
  const isDefault = category.id === `others-${category.type}`;
  async function toggleArchived() {
    if (archiving) return;
    const action = category.archived ? "unarchive" : "archive";
    lastArchive.current = mutationKey(lastArchive.current, `${action}:${category.id}`, {});
    setArchiving(true);
    setArchiveError("");
    try {
      await (category.archived ? writes.unarchiveCategory : writes.archiveCategory)(category.id, {
        key: lastArchive.current.key,
      });
      lastArchive.current = undefined;
      notifySaved(category.archived ? "Category unarchived" : "Category archived");
    } catch (problem) {
      setArchiveError(errorMessage(problem, `Could not ${action} the category. Try again.`));
    } finally {
      setArchiving(false);
    }
  }
  if (renaming)
    return (
      <div className="min-w-0 px-4 py-3">
        <SaveForm
          label="Save name"
          saved="Category renamed"
          // The version is part of the body, so a retry after a conflict is a new request.
          body={(form) => ({ name: form.text("category_name"), version: category.version })}
          send={(body, key) => writes.renameCategory(category.id, body, { key })}
          onSaved={() => setRenaming(false)}
          secondary={
            <Button type="button" variant="ghost" onClick={() => setRenaming(false)}>
              Cancel
            </Button>
          }
        >
          <TextField
            label={`Rename ${category.name}`}
            name="category_name"
            defaultValue={category.name}
            maxLength={120}
            required
            autoFocus
          />
        </SaveForm>
      </div>
    );
  return (
    <div className="min-w-0">
      <div className="flex min-h-12 min-w-0 items-center justify-between gap-3 py-1 pr-1 pl-4">
        <span
          className={cn(
            "min-w-0 break-words whitespace-pre-wrap",
            category.archived && "text-muted-foreground",
          )}
        >
          {category.name}
        </span>
        <span className="flex shrink-0 items-center gap-1">
          {isDefault ? (
            <span className="text-caption font-normal text-muted-foreground">Default</span>
          ) : null}
          {category.archived ? <Badge variant="outline">Archived</Badge> : null}
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={`Rename ${category.name}`}
            title="Rename"
            onClick={() => setRenaming(true)}
          >
            <Pencil />
          </Button>
          {!isDefault ? (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={`${category.archived ? "Unarchive" : "Archive"} ${category.name}`}
              title={category.archived ? "Unarchive" : "Archive"}
              disabled={archiving}
              onClick={() => void toggleArchived()}
            >
              {category.archived ? <ArchiveRestore /> : <Archive />}
            </Button>
          ) : null}
        </span>
      </div>
      {archiveError ? (
        <div className="px-4 pb-3">
          <ErrorMessage error={archiveError} />
        </div>
      ) : null}
    </div>
  );
}

export function CategorySettings({ categories }: { categories: Category[] }) {
  const writes = useWrites();
  return (
    <>
      {(["expense", "income"] as const).map((type) => {
        const title = type === "expense" ? "Expense categories" : "Income categories";
        const members = [
          ...categories.filter((c) => c.type === type && !c.archived),
          ...categories.filter((c) => c.type === type && c.archived),
        ];
        return (
          <section key={type} aria-label={title} className="min-w-0">
            <Section title={title}>
              <List>
                {members.map((c) => (
                  <CategoryRow key={c.id} category={c} />
                ))}
                <div className="min-w-0 bg-muted/40 px-4 py-3">
                  {/* Not keyed by the category count: creating one category must not wipe
                      a half-typed name in the other form. This form clears only itself. */}
                  <SaveForm
                    label="Add category"
                    saved="Category created"
                    resetOnSuccess
                    body={(form) => ({
                      name: form.text(`${type}_category_name`),
                      type,
                    })}
                    send={(body, key) => writes.createCategory(body, { key })}
                  >
                    <TextField
                      label="Category name"
                      name={`${type}_category_name`}
                      maxLength={120}
                      required
                      placeholder={type === "expense" ? "Groceries, rent, or school" : "Salary or a side job"}
                    />
                  </SaveForm>
                </div>
              </List>
              <p className="text-caption font-normal text-muted-foreground">
                One category per record. Names appear exactly as you type them. An archived
                category keeps its records but is not offered for new ones.
              </p>
            </Section>
          </section>
        );
      })}
    </>
  );
}
