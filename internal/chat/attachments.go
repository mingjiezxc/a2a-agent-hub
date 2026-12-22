package chat

import (
	"context"
	"log/slog"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// attachmentReadTimeout bounds reading one attachment for inline delivery.
const attachmentReadTimeout = 15 * time.Second

// buildA2AAttachments converts the turn's saved attachments into A2A message
// attachments. Small files are read into memory and inlined; larger files (or
// files over the per-message budget, or read failures) are delivered as
// metadata only so the turn still knows about them.
func (s *Service) buildA2AAttachments(ctx context.Context, userID string, atts []turn.Attachment) []a2a.MessageAttachment {
	if len(atts) == 0 {
		return nil
	}
	out := make([]a2a.MessageAttachment, 0, len(atts))
	var used int64
	for _, att := range atts {
		item := a2a.MessageAttachment{
			ID:        att.ID,
			Name:      att.Name,
			Kind:      att.Kind,
			MIME:      att.MIME,
			SizeBytes: att.SizeBytes,
			SHA256:    att.SHA256,
			Bucket:    att.Bucket,
			ObjectKey: att.ObjectKey,
			URL:       att.URL,
		}
		remaining := s.inlineTotalBytes - used
		limit := s.inlineMaxBytes
		if remaining < limit {
			limit = remaining
		}
		if s.attachments != nil && att.ID != "" && att.SizeBytes > 0 && limit > 0 &&
			att.SizeBytes <= s.inlineMaxBytes && att.SizeBytes <= limit {
			readCtx, cancel := context.WithTimeout(ctx, attachmentReadTimeout)
			data, err := s.attachments.Read(readCtx, userID, domain.Attachment{
				ID: att.ID, Bucket: att.Bucket, ObjectKey: att.ObjectKey, SizeBytes: att.SizeBytes,
			}, limit)
			cancel()
			if err != nil {
				slog.Warn("chat: inline attachment read failed, delivering metadata only",
					"attachment_id", att.ID, "error", err)
			} else if int64(len(data)) <= remaining {
				// Re-check the actual bytes: metadata may understate the object.
				item.Data = data
				used += int64(len(data))
			} else {
				slog.Warn("chat: inline attachment exceeds remaining budget, delivering metadata only",
					"attachment_id", att.ID, "bytes", len(data), "remaining", remaining)
			}
		}
		out = append(out, item)
	}
	return out
}
