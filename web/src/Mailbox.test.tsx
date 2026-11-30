// @vitest-environment jsdom

import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { Mail, Node, Participant } from "./api";
import { Mailbox } from "./Mailbox";

beforeAll(() => {
  (globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean })
    .IS_REACT_ACT_ENVIRONMENT = true;
});

const nodes: Node[] = [
  { id: "c_opt_a", type: "text", x: 0, y: 0, width: 300, height: 200, sp_title: "Option A" },
];

const participants: Participant[] = [
  { actor: "kai", actor_kind: "human" },
  { actor: "claude-code", actor_kind: "agent" },
  { actor: "reader-agent", actor_kind: null },
];

const sampleMail: Mail[] = [
  {
    id: "msg_1",
    from: "claude-code",
    from_kind: "agent",
    to: "kai",
    card_id: "c_opt_a",
    card_title: "Option A",
    body: "Please inspect Option A.",
    created_at: new Date().toISOString(),
    read: false,
    read_at: null,
  },
  {
    id: "msg_2",
    from: "kai",
    from_kind: "human",
    to: "*",
    card_id: null,
    card_title: null,
    body: "Board-wide update",
    created_at: new Date().toISOString(),
    read: true,
    read_at: null,
  },
];

let host: HTMLDivElement | null = null;
let root: ReturnType<typeof createRoot> | null = null;

afterEach(() => {
  if (root) act(() => root!.unmount());
  host?.remove();
  root = null;
  host = null;
});

function render(element: ReactNode): HTMLDivElement {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(element));
  return host;
}

function setValue(el: HTMLSelectElement | HTMLTextAreaElement | HTMLInputElement, value: string): void {
  const proto = el instanceof HTMLTextAreaElement
    ? HTMLTextAreaElement.prototype
    : el instanceof HTMLSelectElement
      ? HTMLSelectElement.prototype
      : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")!.set!;
  setter.call(el, value);
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
}

describe("Mailbox panel", () => {
  it("renders direct and board-wide messages, jumps to linked cards, pages older, and marks read explicitly", async () => {
    const onFocusCard = vi.fn();
    const onMarkRead = vi.fn().mockResolvedValue(undefined);
    const onSend = vi.fn().mockResolvedValue(true);
    const onNotify = vi.fn().mockResolvedValue(undefined);
    const onLoadOlder = vi.fn().mockResolvedValue(undefined);

    const container = render(
      <Mailbox
        mail={sampleMail}
        hasMore
        loadingOlder={false}
        participants={participants}
        nodes={nodes}
        viewer="kai"
        sending={false}
        notifying={false}
        onSend={onSend}
        onMarkRead={onMarkRead}
        onNotify={onNotify}
        onLoadOlder={onLoadOlder}
        onFocusCard={onFocusCard}
      />,
    );

    expect(container.querySelector("h2")?.textContent).toBe("Mailbox (1)");
    expect(container.querySelectorAll(".mail-row")).toHaveLength(2);
    expect(container.textContent).toContain("Please inspect Option A.");
    expect(container.textContent).toContain("Board-wide update");

    const loadOlder = container.querySelector<HTMLButtonElement>(".mail-load-more button")!;
    await act(async () => { loadOlder.click(); });
    expect(onLoadOlder).toHaveBeenCalledTimes(1);

    const cardChip = container.querySelector<HTMLButtonElement>(".mail-card-chip")!;
    act(() => cardChip.click());
    expect(onFocusCard).toHaveBeenCalledWith("c_opt_a");

    const ackButton = container.querySelector<HTMLButtonElement>(".mail-ack")!;
    await act(async () => { ackButton.click(); });
    expect(onMarkRead).toHaveBeenCalledWith(["msg_1"]);

    // Unread filter hides already-read messages.
    const filterButton = container.querySelector<HTMLButtonElement>(".mail-filter")!;
    act(() => filterButton.click());
    expect(container.querySelectorAll(".mail-row")).toHaveLength(1);
    expect(container.textContent).not.toContain("Board-wide update");
  });

  it("retains the draft on a rejected send and clears it on a subsequent successful retry", async () => {
    const onSend = vi.fn()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true);
    const onNotify = vi.fn().mockResolvedValue(undefined);

    const container = render(
      <Mailbox
        mail={[]}
        participants={participants}
        nodes={nodes}
        viewer="kai"
        sending={false}
        notifying={false}
        onSend={onSend}
        onMarkRead={vi.fn().mockResolvedValue(undefined)}
        onNotify={onNotify}
        onFocusCard={vi.fn()}
      />,
    );

    const recipientSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Mail recipient"]')!;
    const cardSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Link a card"]')!;
    const textarea = container.querySelector<HTMLTextAreaElement>("textarea")!;
    const form = container.querySelector<HTMLFormElement>(".mail-composer")!;

    act(() => {
      setValue(recipientSelect, "reader-agent");
      setValue(cardSelect, "c_opt_a");
      setValue(textarea, "retry me");
    });

    // First attempt fails (returns false): draft MUST stay intact.
    await act(async () => {
      form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    expect(onSend).toHaveBeenNthCalledWith(1, "reader-agent", "retry me", "c_opt_a");
    expect(textarea.value).toBe("retry me");
    expect(onNotify).not.toHaveBeenCalled();

    // Subsequent retry succeeds (returns true): draft clears cleanly.
    await act(async () => {
      form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    expect(onSend).toHaveBeenNthCalledWith(2, "reader-agent", "retry me", "c_opt_a");
    expect(textarea.value).toBe("");
    expect(onNotify).not.toHaveBeenCalled();

    const notifySelect = container.querySelector<HTMLSelectElement>('select[aria-label="Notify recipient"]')!;
    const notifyButton = container.querySelector<HTMLButtonElement>(".mail-notify-bar button")!;
    act(() => setValue(notifySelect, "*"));
    await act(async () => { notifyButton.click(); });
    expect(onNotify).toHaveBeenCalledWith(["*"]);
  });

  it("resets the draft when remounted across a board or connection identity change", () => {
    const props = {
      mail: [],
      participants,
      nodes,
      viewer: "kai",
      sending: false,
      notifying: false,
      onSend: vi.fn().mockResolvedValue(true),
      onMarkRead: vi.fn().mockResolvedValue(undefined),
      onNotify: vi.fn().mockResolvedValue(undefined),
      onFocusCard: vi.fn(),
    };
    const container = render(<Mailbox key={1} {...props} />);
    const textarea = container.querySelector<HTMLTextAreaElement>("textarea")!;
    act(() => setValue(textarea, "private draft for board 1"));
    expect(textarea.value).toBe("private draft for board 1");

    // Remount with new LoadedBoard key (board or server switch).
    act(() => root!.render(<Mailbox key={2} {...props} />));
    expect(container.querySelector<HTMLTextAreaElement>("textarea")!.value).toBe("");
  });

  it("keeps Load older available when Unread filter hides every loaded read message", async () => {
    const onLoadOlder = vi.fn().mockResolvedValue(undefined);
    const allRead: Mail[] = [
      {
        ...sampleMail[0]!,
        id: "msg_read_1",
        read: true,
        read_at: "2026-11-30T12:00:00.000Z",
      },
    ];

    const container = render(
      <Mailbox
        mail={allRead}
        hasMore
        loadingOlder={false}
        participants={participants}
        nodes={nodes}
        viewer="kai"
        sending={false}
        notifying={false}
        onSend={vi.fn().mockResolvedValue(true)}
        onMarkRead={vi.fn().mockResolvedValue(undefined)}
        onNotify={vi.fn().mockResolvedValue(undefined)}
        onLoadOlder={onLoadOlder}
        onFocusCard={vi.fn()}
      />,
    );

    // Switch to Unread: visible list is empty, yet Load older MUST remain rendered and clickable.
    const filterButton = container.querySelector<HTMLButtonElement>(".mail-filter")!;
    act(() => filterButton.click());
    expect(container.querySelectorAll(".mail-row")).toHaveLength(0);
    expect(container.querySelector(".empty")?.textContent).toContain("No unread mail");

    const loadOlder = container.querySelector<HTMLButtonElement>(".mail-load-more button");
    expect(loadOlder).not.toBeNull();
    await act(async () => { loadOlder!.click(); });
    expect(onLoadOlder).toHaveBeenCalledTimes(1);
  });

  it("submits all loaded unread IDs via Mark all read even past 200 messages", async () => {
    const onMarkRead = vi.fn().mockResolvedValue(undefined);
    const manyUnread: Mail[] = Array.from({ length: 250 }, (_, i) => ({
      ...sampleMail[0]!,
      id: `msg_${i + 1}`,
      body: `message ${i + 1}`,
      read: false,
      read_at: null,
    }));

    const container = render(
      <Mailbox
        mail={manyUnread}
        participants={participants}
        nodes={nodes}
        viewer="kai"
        sending={false}
        notifying={false}
        onSend={vi.fn().mockResolvedValue(true)}
        onMarkRead={onMarkRead}
        onNotify={vi.fn().mockResolvedValue(undefined)}
        onFocusCard={vi.fn()}
      />,
    );

    expect(container.querySelector("h2")?.textContent).toBe("Mailbox (250)");
    const markAll = [...container.querySelectorAll<HTMLButtonElement>(".mail-header-actions button")]
      .find((b) => b.textContent === "Mark all read")!;
    await act(async () => { markAll.click(); });
    expect(onMarkRead).toHaveBeenCalledTimes(1);
    expect(onMarkRead.mock.calls[0]![0]).toHaveLength(250);
  });
});
