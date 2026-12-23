package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	goimage "image"
	_ "image/jpeg" // decoders for PreviewImages
	_ "image/png"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"hmd/internal/auth"
	"hmd/internal/search"
	"hmd/internal/wiki"
)

// UploadCapabilityTTL bounds how long a capability upload URL stays usable.
const UploadCapabilityTTL = 10 * time.Minute

// CanonicalAttachmentFilename reduces a caller-supplied filename to the single
// attachment filename shape HMD stores: the base name only, its stem slugified
// and its extension lower-cased. It is the one filename rule shared by MCP
// capability issuing and the HTTP upload transport, so neither can diverge.
func CanonicalAttachmentFilename(input string) (string, error) {
	filename := filepath.Base(input)
	ext := filepath.Ext(filename)
	name := wiki.Slugify(filename[:len(filename)-len(ext)])
	if name == "" {
		return "", errors.New("filename is not allowed")
	}
	return name + strings.ToLower(ext), nil
}

// UploadGrant is a one-use attachment upload permission bound to an owning
// page, a canonical filename and the issuing actor.
type UploadGrant struct {
	Slug     string
	Filename string
	Token    string
	Expires  time.Time
}

// IssueUploadCapability canonicalises filename and mints a bounded, one-use
// capability bound to the caller, the owning page and the canonical filename.
// It never grants unrestricted write access: redeeming the capability only
// uploads that one filename to that one page.
func (a *API) IssueUploadCapability(ctx context.Context, slug, filename string) (*UploadGrant, error) {
	if err := a.requireSlugWrite(ctx, slug); err != nil {
		return nil, err
	}
	ns, _ := wiki.NamespaceFor(slug)
	if err := a.requireNamespaceExists(ns); err != nil {
		return nil, err
	}
	canonical, err := CanonicalAttachmentFilename(filename)
	if err != nil {
		return nil, InvalidInput(err.Error(), err)
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, Unavailable("creating upload URL", err)
	}
	actor, _ := Username(ctx)
	expires := time.Now().Add(UploadCapabilityTTL)
	tokenString := fmt.Sprintf("%x", token)
	capability := UploadCapability{Slug: slug, Filename: canonical, User: actor, Expires: expires}
	if principal, ok := auth.TokenPrincipalFromContext(ctx); ok {
		capability.TokenDigest = principal.Digest
		if principal.GrantID != "" {
			capability.OAuthGrantID = principal.GrantID
			capability.OAuthFamilyID = principal.FamilyID
			capability.OAuthScopes = append([]string(nil), principal.Scopes...)
		}
	}
	if err := a.addUploadCapability(tokenString, capability); err != nil {
		return nil, Busy(err.Error())
	}
	return &UploadGrant{Slug: slug, Filename: canonical, Token: tokenString, Expires: expires}, nil
}

// AttachmentUploadInput describes one authenticated attachment upload.
// Identity always comes from the context, never a submitted actor field.
type AttachmentUploadInput struct {
	Slug     string
	Filename string
	Content  []byte
}

// AttachmentUpload is a committed attachment. Indexed reports whether the
// derived document index holds the current revision; IndexWarning is non-empty
// when the commit is durable but indexing is pending.
type AttachmentUpload struct {
	Slug         string
	Filename     string
	Indexed      bool
	IndexWarning string
}

// UploadAttachment checks the caller's write access, then uses the same
// canonicalisation and atomic file/sidecar commit pipeline as capability
// redemption. Storage and extraction rules cannot diverge between transports.
func (a *API) UploadAttachment(ctx context.Context, in AttachmentUploadInput) (*AttachmentUpload, error) {
	if err := a.requireSlugWrite(ctx, in.Slug); err != nil {
		return nil, err
	}
	ns, _ := wiki.NamespaceFor(in.Slug)
	if err := a.requireNamespaceExists(ns); err != nil {
		return nil, err
	}
	actor, _ := Username(ctx)
	return a.uploadAttachment(ctx, in, "", actor)
}

// RedeemUploadCapability consumes the server-issued capability before checking
// the filename. Its stored owner, filename and actor are authoritative; the
// unauthenticated transport cannot manufacture a principal or widen the grant.
func (a *API) RedeemUploadCapability(ctx context.Context, token, filename string, content []byte) (*AttachmentUpload, error) {
	if a.readOnly() {
		return nil, Forbidden("instance is read-only")
	}
	capability, ok := a.takeUploadCapability(token)
	if !ok || time.Now().After(capability.Expires) {
		return nil, NotFound("upload URL not found or expired")
	}
	ns, _ := wiki.NamespaceFor(capability.Slug)
	if capability.OAuthGrantID != "" {
		if a.uploadAuthorizer == nil ||
			!a.uploadAuthorizer.AuthorizeUpload(ctx, capability.OAuthGrantID, capability.OAuthFamilyID, capability.User, capability.Slug, capability.OAuthScopes) {
			return nil, NotFound("upload URL not found or expired")
		}
	} else if capability.TokenDigest != "" && a.auth != nil {
		if !a.auth.VerifyPATForNamespace(capability.User, capability.TokenDigest, ns, ScopeWrite, false) {
			return nil, NotFound("upload URL not found or expired")
		}
	} else if a.auth != nil && capability.User != "" {
		if !a.auth.UserCanAccessNamespace(capability.User, ns, ScopeWrite, false) {
			return nil, NotFound("upload URL not found or expired")
		}
	}
	if err := a.requireNamespaceExists(ns); err != nil {
		return nil, NotFound("upload URL not found or expired")
	}
	return a.uploadAttachment(ctx, AttachmentUploadInput{
		Slug: capability.Slug, Filename: filename, Content: content,
	}, capability.Filename, capability.User)
}

func (a *API) uploadAttachment(ctx context.Context, in AttachmentUploadInput, expectedFilename, actor string) (*AttachmentUpload, error) {
	if !wiki.ValidPageSlug(in.Slug) {
		return nil, InvalidInput("invalid slug", nil)
	}
	filename, err := CanonicalAttachmentFilename(in.Filename)
	if err != nil {
		return nil, InvalidInput(err.Error(), err)
	}
	if expectedFilename != "" && filename != expectedFilename {
		return nil, InvalidInput("filename does not match upload URL", nil)
	}
	var extracted []byte
	if a.index != nil {
		if text, ok := a.index.ExtractAttachment(ctx, bytes.NewReader(in.Content), filename, in.Content); ok {
			extracted = text
		}
	}
	name, email := a.authorFor(actor)
	attachment, err := a.store.SaveAttachment(in.Slug, filename, in.Content, extracted, "Add attachment "+filename, name, email)
	if err != nil {
		return nil, Unavailable("saving attachment", err)
	}
	upload := &AttachmentUpload{Slug: in.Slug, Filename: filename}
	if a.index != nil && a.index.DocumentsEnabled() {
		path := attachment.Path
		file, hash, openErr := a.store.OpenAttachment(path)
		if openErr != nil {
			upload.IndexWarning = "attachment indexing pending"
			slog.Warn("attachment indexing failed", "path", path, "err", openErr)
		} else {
			if closeErr := file.Close(); closeErr != nil {
				slog.Warn("closing indexed attachment", "path", path, "err", closeErr)
			}
			if indexErr := a.index.ReconcileAttachmentPath(context.WithoutCancel(ctx), path, hash); indexErr != nil {
				upload.IndexWarning = "attachment indexing pending"
				slog.Warn("attachment indexing failed", "path", path, "err", indexErr)
			} else {
				upload.Indexed = a.index.AttachmentIndexed(path, hash)
			}
		}
	}
	slog.Info("attachment uploaded", "slug", in.Slug, "filename", filename, "author", name)
	return upload, nil
}

// OpenAttachmentForRead opens a page's attachment for streaming to a reader.
// The slug must be a valid page, the caller must hold access to its namespace,
// and an anonymous caller may only read an attachment on a public page. The
// returned file is positioned at the start and must be closed by the caller.
func (a *API) OpenAttachmentForRead(ctx context.Context, slug, filename string) (io.ReadSeekCloser, error) {
	if !wiki.ValidPageSlug(slug) {
		return nil, NotFound("attachment not found")
	}
	if err := a.requirePageRead(ctx, slug); err != nil {
		if CategoryOf(err) == CategoryNotFound {
			return nil, NotFound("attachment not found")
		}
		return nil, err
	}
	if filepath.Base(filename) != filename {
		return nil, NotFound("attachment not found")
	}
	if a.store == nil {
		return nil, NotFound("attachment not found")
	}
	attachment, ok := a.store.FindAttachment(slug, filename)
	if !ok {
		return nil, NotFound("attachment not found")
	}
	file, _, err := a.store.OpenAttachment(attachment.Path)
	if err != nil {
		return nil, NotFoundCause("attachment not found", err)
	}
	return file, nil
}

// ReadAttachment returns the cached extracted text of an attachment after
// verifying it still matches the current source blob; a stale extraction is
// rejected rather than returned.
func (a *API) ReadAttachment(ctx context.Context, slug, filename string) (string, error) {
	if err := a.RequireScope(ctx, ScopeRead); err != nil {
		return "", err
	}
	if !wiki.ValidPageSlug(slug) {
		return "", InvalidInput("invalid page identifier", nil)
	}
	if !a.CanReadSlug(ctx, slug) {
		return "", Forbidden("namespace access denied")
	}
	if filepath.Base(filename) != filename {
		return "", InvalidInput("filename must not contain a path", nil)
	}
	attachment, ok := a.store.FindAttachment(slug, filename)
	if !ok {
		return "", NotFound("attachment not found")
	}
	path := attachment.Path
	source, hash, err := a.store.OpenAttachment(path)
	if err != nil {
		return "", NotFound("attachment not found")
	}
	if err := source.Close(); err != nil {
		slog.Warn("closing attachment", "path", path, "err", err)
	}
	sidecar, err := a.store.OpenExtractedAttachment(path)
	if err != nil {
		return "", NotFound("attachment has no cached extraction")
	}
	content, err := io.ReadAll(io.LimitReader(sidecar, search.AttachmentMaxExtractedBytes+256))
	closeErr := sidecar.Close()
	if err != nil {
		return "", Unavailable("reading extracted attachment", err)
	}
	if closeErr != nil {
		return "", Unavailable("closing extracted attachment", closeErr)
	}
	text, ok := search.DecodeExtractedAttachment(hash, content)
	if !ok {
		return "", InvalidInput("attachment extraction is stale", nil)
	}
	return text, nil
}

// LegacyAttachments reports whether attachments in the previous top-level
// layout are waiting to be moved into their namespaces.
func (a *API) LegacyAttachments() bool {
	return a.store != nil && !a.readOnly() && a.store.LegacyAttachments()
}

// LegacyAttachmentNamespace is a namespace that still has attachments in the
// old top-level layout. Exists says whether the namespace is still there, so
// its files can be moved; a gone namespace's files can only be deleted.
type LegacyAttachmentNamespace struct {
	Namespace string
	Files     int
	Exists    bool
}

// LegacyAttachmentStatus lists the namespaces that still have attachments in
// the old top-level layout, in name order.
func (a *API) LegacyAttachmentStatus() ([]LegacyAttachmentNamespace, error) {
	if a.store == nil {
		return nil, nil
	}
	found, err := a.store.LegacyAttachmentStatus()
	namespaces := make([]LegacyAttachmentNamespace, 0, len(found))
	for _, n := range found {
		namespaces = append(namespaces, LegacyAttachmentNamespace{Namespace: n.Namespace, Files: n.Files, Exists: n.Exists})
	}
	return namespaces, err
}

// DeleteOrphanedAttachments deletes the old-layout attachments of a namespace
// that no longer exists, in one commit.
func (a *API) DeleteOrphanedAttachments(ctx context.Context, namespace string) (int, error) {
	if err := a.RequireScope(ctx, ScopeAdmin); err != nil {
		return 0, err
	}
	username, _ := Username(ctx)
	name, email := a.authorFor(username)
	deleted, err := a.store.DeleteLegacyAttachments(namespace, "Delete old attachments of "+namespace, name, email)
	if err != nil {
		return 0, InvalidInput(err.Error(), err)
	}
	slog.Info("orphaned attachments deleted", "namespace", namespace, "attachments", deleted, "author", name)
	return deleted, nil
}

// MigrateAttachments moves legacy attachments into their namespaces'
// .attachments folders in one commit. Their URLs do not change, so pages that
// link to them need no edits.
func (a *API) MigrateAttachments(ctx context.Context) (int, error) {
	if err := a.RequireScope(ctx, ScopeAdmin); err != nil {
		return 0, err
	}
	username, _ := Username(ctx)
	name, email := a.authorFor(username)
	moved, err := a.store.MigrateLegacyAttachments("Move attachments into namespace folders", name, email)
	if err != nil {
		return 0, Unavailable("moving attachments", err)
	}
	slog.Info("attachments migrated", "attachments", moved, "author", name)
	return moved, nil
}

// PreviewImage is a namespace attachment that can serve as a link preview
// image. Width and Height are zero when the file cannot be decoded.
type PreviewImage struct {
	Ref           string // page/filename relative to the namespace, as the namespace image setting names it
	Bytes         int64
	Width, Height int
}

// PreviewImages lists the namespace's PNG and JPEG attachments, sorted by
// reference, for choosing the link preview image.
func (a *API) PreviewImages(ctx context.Context, namespace string) ([]PreviewImage, error) {
	if !wiki.ValidNamespaceName(namespace) {
		return nil, InvalidInput("invalid namespace", nil)
	}
	if !a.CanManageNamespace(ctx, namespace) {
		if err := a.RequireScope(ctx, ScopeAdmin); err != nil {
			return nil, err
		}
		return nil, Forbidden("namespace access denied")
	}
	if a.store == nil {
		return nil, nil
	}
	attachments, err := a.store.ListAttachments()
	if err != nil {
		return nil, Unavailable("listing attachments", err)
	}
	images := []PreviewImage{}
	for _, attachment := range attachments {
		ns, page := wiki.NamespaceFor(attachment.Slug)
		if ns != namespace || !wiki.PreviewImageFile(attachment.Filename) {
			continue
		}
		image := PreviewImage{Ref: page + "/" + attachment.Filename}
		file, _, err := a.store.OpenAttachment(attachment.Path)
		if err != nil {
			continue
		}
		if info, err := file.Stat(); err == nil {
			image.Bytes = info.Size()
		}
		if cfg, _, err := goimage.DecodeConfig(file); err == nil {
			image.Width, image.Height = cfg.Width, cfg.Height
		}
		if err := file.Close(); err != nil {
			slog.Warn("closing attachment", "path", attachment.Path, "err", err)
		}
		images = append(images, image)
	}
	return images, nil
}
