import { useEffect, useRef, useState } from "react";

export function NotifyAgentButton({ recipients, sending, onNotify }: {
  recipients: string[];
  sending: boolean;
  onNotify: (recipient: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const single = recipients.length === 1 ? recipients[0] : undefined;
  const expanded = !single && open;
  useEffect(() => {
    if (!expanded) return;
    const dismiss = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, [expanded]);

  const send = (recipient: string) => {
    setOpen(false);
    button.current?.focus();
    onNotify(recipient);
  };

  return (
    <div className="notify-agent" ref={root}
         onBlur={(event) => {
           if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) setOpen(false);
         }}
         onKeyDown={(event) => {
           if (event.key === "Escape" && expanded) {
             event.stopPropagation();
             setOpen(false);
             button.current?.focus();
           }
         }}>
      <button ref={button} type="button"
              aria-expanded={single ? undefined : expanded}
              title={single ? `Ask ${single} to check this board`
                : "Choose an agent to notify"}
              aria-disabled={sending}
              onClick={() => {
                if (sending) return;
                if (single) send(single);
                else setOpen((wasOpen) => !wasOpen);
              }}>
        {sending ? "Notifying…" : "Notify agent"}
      </button>
      {expanded && (
        <div className="notify-agent-menu" role="group" aria-label="Notify an agent">
          {recipients.map((recipient) => (
            <button type="button" key={recipient}
                    onClick={() => send(recipient)}>{recipient}</button>
          ))}
          <form onSubmit={(event) => {
            event.preventDefault();
            if (name.trim()) send(name.trim());
          }}>
            <label>
              Agent name
              <input value={name} maxLength={64} onChange={(event) => setName(event.target.value)} />
            </label>
            <button type="submit" disabled={!name.trim()}>Notify</button>
          </form>
        </div>
      )}
    </div>
  );
}
