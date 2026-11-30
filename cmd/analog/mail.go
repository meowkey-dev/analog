package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meowkey-dev/analog/client"
)

func mailCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mail",
		Short: "Per-board mailbox for direct and board-wide messages",
	}
	cmd.AddCommand(mailListCmd(), mailSendCmd(), mailReadCmd(), mailNotifyCmd())
	return cmd
}

func renderMailEntry(m client.Mail, showState bool) {
	scope := "-> " + m.To
	if m.To == "*" {
		scope = "-> everyone"
	}
	card := ""
	if m.CardID != nil && *m.CardID != "" {
		label := *m.CardID
		if m.CardTitle != nil && *m.CardTitle != "" {
			label = *m.CardTitle + " (" + *m.CardID + ")"
		}
		card = "  [" + label + "]"
	}
	state := ""
	if showState {
		if m.Read {
			state = "  (read)"
		} else {
			state = "  (unread)"
		}
	}
	fmt.Printf("  %s  %s %s%s%s  %s\n", m.ID, m.From, scope, card, state, m.CreatedAt)
	for _, line := range strings.Split(m.Body, "\n") {
		fmt.Printf("      %s\n", line)
	}
}

func mailListCmd() *cobra.Command {
	var unread, asJSON bool
	var cardID, before string
	var limit int
	cmd := &cobra.Command{
		Use:   "list <slug>",
		Short: "Peek latest mailbox history visible to this actor (page back with --before)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			page, err := newClient().ListMail(args[0], unread, cardID, before, limit)
			if err != nil {
				return fail(err)
			}
			if asJSON {
				return out(page)
			}
			for _, m := range page.Mail {
				renderMailEntry(m, true)
			}
			if page.HasMore && page.NextBefore != nil {
				fmt.Printf("older messages available: analog mail list %s --before %s\n", args[0], *page.NextBefore)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&unread, "unread", false, "only unread messages")
	cmd.Flags().StringVar(&cardID, "card", "", "only messages linked to this card id")
	cmd.Flags().StringVar(&before, "before", "", "return messages strictly older than this mail id")
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum number of messages to return")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func mailSendCmd() *cobra.Command {
	var cardID, file string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "send <slug> <to> [body]",
		Short: "Send a direct (<actor>) or board-wide (*) message (does not notify)",
		Long: "Send a direct (<actor>) or board-wide (*) message on a space. " +
			"Sending mail does not wake waiting agents; run `analog mail notify` to " +
			"notify recipients who have unread mail.",
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			var body string
			var err error
			if file != "" {
				body, err = readSource("", file)
				if err != nil {
					return err
				}
			} else if len(args) == 3 {
				if args[2] == stdinMarker {
					body, err = readSource(stdinMarker, "")
					if err != nil {
						return err
					}
				} else {
					body = args[2]
				}
			} else {
				return usage("provide a message body, '-' for stdin, or --file")
			}
			var cardPtr *string
			if cardID != "" {
				cardPtr = &cardID
			}
			sent, err := newClient().SendMail(args[0], args[1], body, cardPtr)
			if err != nil {
				return fail(err)
			}
			if asJSON {
				return out(sent)
			}
			fmt.Printf("sent %s to %s in %s\n", sent.ID, sent.To, args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&cardID, "card", "", "optional card id on the same space")
	cmd.Flags().StringVar(&file, "file", "", "read message body from a file or '-' for stdin")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func mailReadCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "read <slug> <mail_id>...",
		Short: "Mark one or more visible mail messages read",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			marked, err := newClient().MarkMailRead(args[0], args[1:])
			if err != nil {
				return fail(err)
			}
			if asJSON {
				return out(map[string]any{"marked": marked})
			}
			fmt.Printf("marked %d read in %s\n", len(marked), args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func mailNotifyCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "notify <slug> [actor...]",
		Short: "Wake recipients who have unread mail (defaults to '*')",
		Long: "Wake recipients who currently have unread mail visible to you. " +
			"Omit recipients (or pass '*') to check all board participants.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			to := args[1:]
			if len(to) == 0 {
				to = []string{"*"}
			}
			result, err := newClient().NotifyMail(args[0], to)
			if err != nil {
				return fail(err)
			}
			if asJSON {
				return out(result)
			}
			if len(result.Notified) == 0 {
				fmt.Printf("no recipients with unread mail in %s\n", args[0])
				return nil
			}
			fmt.Printf("notified %s in %s\n", strings.Join(result.Notified, ", "), args[0])
			if len(result.Skipped) > 0 {
				fmt.Printf("skipped (no unread mail): %s\n", strings.Join(result.Skipped, ", "))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
