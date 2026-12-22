package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Higangssh/homebutler/internal/registry"
)

// recordImages fills in the digest of each container's image, so that a drill
// months later can run what the data was written by and not whatever the tag
// means by then. An image that was built here has none, and one that was deleted
// under its container cannot be asked; neither is a reason to fail a backup.
func recordImages(ctx context.Context, containers []container) {
	args := []string{"image", "inspect", "--format", "{{.Id}} {{json .RepoDigests}}"}
	for _, c := range containers {
		if c.ImageID != "" && !slices.Contains(args, c.ImageID) {
			args = append(args, c.ImageID)
		}
	}
	if len(args) == 4 {
		return
	}
	// With one of them missing docker answers for the rest, and fails.
	out, _ := execDocker(ctx, nil, args...)
	digests := map[string][]string{}
	for _, line := range strings.Split(out, "\n") {
		id, list, _ := strings.Cut(line, " ")
		var all []string
		if json.Unmarshal([]byte(list), &all) == nil {
			digests[id] = all
		}
	}
	for i := range containers {
		containers[i].ImageDigest = digestFor(containers[i].Image, digests[containers[i].ImageID])
	}
}

// digestFor picks from an image's digests the one of the repository it was
// started from. The same image can have been pulled from two.
func digestFor(image string, digests []string) string {
	if len(digests) == 0 {
		return ""
	}
	if ref, err := registry.ParseReference(image); err == nil {
		for _, d := range digests {
			if name, _, ok := registry.RepoDigest(d); ok && name == ref.Name() {
				return d
			}
		}
	}
	return digests[0]
}

// Whoever wrote the archive wrote these, and docker would take anything else for
// the name of an image, or for an option.
var (
	imageID     = regexp.MustCompile(`^(sha256:)?[0-9a-f]{64}$`)
	imageDigest = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$`)
)

// drillImage decides which image a drill runs a service on: the very one the
// backup was taken from if it is here or can be pulled, and otherwise what the
// service's image name means today. note says so when it is not the same one, and
// name is what to call it.
func drillImage(ctx context.Context, svc *ServiceInfo) (image, name, note string, err error) {
	digests := func(ref string) (list string, here bool) {
		list, err := dockerCmdContext(ctx, "image", "inspect", "--format", "{{json .RepoDigests}}", ref)
		return list, err == nil
	}
	id, digest := svc.ImageID, svc.ImageDigest
	if !imageID.MatchString(id) {
		id = ""
	}
	if !imageDigest.MatchString(digest) {
		digest = ""
	}
	if id != "" {
		if list, here := digests(id); here {
			if digest != "" && strings.Contains(list, `"`+digest+`"`) {
				return id, digest, "", nil
			}
			return id, id, "", nil
		}
	}
	if digest != "" {
		if _, here := digests(digest); here {
			return digest, digest, "", nil
		}
		if _, err = dockerCmdContext(ctx, "pull", digest); err == nil {
			return digest, digest, "", nil
		}
	}
	if ctx.Err() != nil {
		return "", "", "", ctx.Err()
	}
	switch {
	case digest != "":
		note = fmt.Sprintf("the image the backup was taken from, %s, is not here and could not be pulled (%v)", digest, err)
	case id != "":
		note = "the image the backup was taken from is not here any more, and it has no digest to pull it by"
	default:
		note = "the archive does not say which build of the image the backup was taken from"
	}
	note += fmt.Sprintf(", so the drill used %s as it is today", svc.Image)
	if _, here := digests(svc.Image); !here {
		if _, err := dockerCmdContext(ctx, "pull", svc.Image); err != nil {
			return "", svc.Image, note, fmt.Errorf("%s could not be pulled: %w", svc.Image, err)
		}
	}
	return svc.Image, svc.Image, note, nil
}
