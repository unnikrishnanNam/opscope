import { useEffect, useId, useState } from "react";
import { api } from "../api.js";
import Button from "../components/Button.jsx";
import { TextInput } from "../components/Field.jsx";
import { DownloadIcon, FlagIcon, TrashIcon } from "../components/icons.jsx";
import { toast } from "../toast.js";
import { exportHref, momentText, pairText } from "./scrubberRequest.js";
import "./TimeTools.css";

// TimeTools sits under the Topology page's time bar (docs/design/time-machine.md,
// M6): name the moment shown as a bookmark, go to or remove the
// namespace's bookmarks, and download a window of its history.
//
//   clusterId, namespace   what they're about
//   at                     the moment shown; null is now
//   span                   { from, to } the export covers (to null: now)
//   bookmarks              bookmarksFor's list; onChanged after adding or removing
//   onGo                   go to a bookmark's moment
//   bookmarkId             the "Bookmark this moment" button's id, for the palette
export default function TimeTools({ clusterId, namespace, at, span, bookmarks, onChanged, onGo, bookmarkId }) {
  const [naming, setNaming] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(false);
  const listId = useId();
  const toggleId = useId();
  // Where the keyboard goes once the form or a row it was in has gone,
  // rather than the page: the Bookmark button after the form; after a
  // removal, once the list has been read again, the Bookmarks button, or
  // the Bookmark button when none is left.
  const [refocus, setRefocus] = useState(null); // { to, count }
  useEffect(() => {
    if (!refocus || naming) return;
    if (refocus.to === "list" && bookmarks.length === refocus.count) return;
    const el = (refocus.to === "list" && document.getElementById(toggleId)) || document.getElementById(bookmarkId);
    el?.focus();
    setRefocus(null);
  }, [refocus, naming, toggleId, bookmarkId, bookmarks.length]);
  const stopNaming = () => {
    setNaming(false);
    setRefocus({ to: "bookmark" });
  };
  const base = `/clusters/${encodeURIComponent(clusterId)}/bookmarks`;

  const save = async (e) => {
    e.preventDefault();
    if (!name.trim()) return;
    setBusy(true);
    try {
      await api(base, { method: "POST", body: { name: name.trim(), namespace, at: new Date(at ?? Date.now()).toISOString() } });
      toast(`Bookmarked ${at === null ? "now" : momentText(at)} as “${name.trim()}”`);
      stopNaming();
      setName("");
      onChanged();
    } catch (err) {
      toast(`Couldn't keep the bookmark: ${err.message}`, { tone: "error" });
    } finally {
      setBusy(false);
    }
  };
  const remove = async (b) => {
    try {
      await api(`${base}/${encodeURIComponent(b.id)}`, { method: "DELETE" });
      toast(`Removed the bookmark “${b.name}”`);
      setRefocus({ to: "list", count: bookmarks.length });
      onChanged();
    } catch (err) {
      toast(`Couldn't remove the bookmark: ${err.message}`, { tone: "error" });
    }
  };

  return (
    <div className="time-tools">
      {naming ? (
        <form className="time-tools-name" onSubmit={save}>
          <TextInput
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="before the 14:00 deploy"
            aria-label={`Name for ${at === null ? "now" : momentText(at)}`}
            maxLength={100}
            autoFocus
            onKeyDown={(e) => e.key === "Escape" && stopNaming()}
          />
          <Button type="submit" size="sm" variant="primary" disabled={!name.trim()} loading={busy}>
            Keep
          </Button>
          <Button size="sm" onClick={stopNaming}>
            Cancel
          </Button>
        </form>
      ) : (
        <Button id={bookmarkId} size="sm" icon={FlagIcon} onClick={() => setNaming(true)}>
          Bookmark this moment
        </Button>
      )}
      {bookmarks.length > 0 && (
        <Button id={toggleId} size="sm" aria-expanded={open} aria-controls={listId} onClick={() => setOpen((o) => !o)}>
          Bookmarks ({bookmarks.length})
        </Button>
      )}
      <Button
        size="sm"
        icon={DownloadIcon}
        className="time-tools-export"
        href={exportHref(clusterId, namespace, span.from, span.to)}
        download
        title="A file of this window of the namespace's history: the state at its start, the changes in it, health and gaps. No values of ConfigMaps or Secrets."
      >
        Export {pairText(span.from, span.to)}
      </Button>
      {open && bookmarks.length > 0 && (
        <ul id={listId} className="time-tools-list">
          {bookmarks.map((b) => (
            <li key={b.id}>
              <FlagIcon size={14} className="time-tools-flag" />
              <span className="time-tools-bookmark">
                <strong>{b.name}</strong> <span className="time-tools-when">{momentText(b.ms)}</span>
                {!b.namespace && <span className="time-tools-when"> · the whole cluster</span>}
              </span>
              <Button size="sm" onClick={() => onGo(b.ms)}>
                Go<span className="visually-hidden"> to {b.name}</span>
              </Button>
              <Button size="sm" variant="quiet" icon={TrashIcon} label={`Remove the bookmark ${b.name}`} onClick={() => remove(b)} />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
