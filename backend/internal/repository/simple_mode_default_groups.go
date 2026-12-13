package repository

import (
	"context"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const simpleModeDefaultGroupDescription = "Auto-created default group"

func ensureSimpleModeDefaultGroups(ctx context.Context, client *dbent.Client) error {
	if client == nil {
		return fmt.Errorf("nil ent client")
	}

	if err := backfillSimpleModeGrokDefaultImageGeneration(ctx, client); err != nil {
		return err
	}

	requiredByPlatform := map[string]int{
		service.PlatformAnthropic:   1,
		service.PlatformOpenAI:      1,
		service.PlatformGemini:      1,
		service.PlatformAntigravity: 2,
		service.PlatformGrok:        1,
	}

	for platform, minCount := range requiredByPlatform {
		count64, err := sqlQueryCount(
			ctx,
			client,
			`SELECT COUNT(*) FROM groups WHERE platform = $1 AND deleted_at IS NULL`,
			platform,
		)
		if err != nil {
			return fmt.Errorf("count groups for platform %s: %w", platform, err)
		}
		count := int(count64)

		if platform == service.PlatformAntigravity {
			if count < minCount {
				for i := count; i < minCount; i++ {
					name := fmt.Sprintf("%s-default-%d", platform, i+1)
					if err := createGroupIfNotExists(ctx, client, name, platform); err != nil {
						return err
					}
				}
			}
			continue
		}

		// Non-antigravity platforms: ensure <platform>-default exists.
		name := platform + "-default"
		if err := createGroupIfNotExists(ctx, client, name, platform); err != nil {
			return err
		}
	}

	return nil
}

func createGroupIfNotExists(ctx context.Context, client *dbent.Client, name, platform string) error {
	exists, err := sqlQueryExists(
		ctx,
		client,
		`SELECT 1 FROM groups WHERE name = $1 AND deleted_at IS NULL LIMIT 1`,
		name,
	)
	if err != nil {
		return fmt.Errorf("check group exists %s: %w", name, err)
	}
	if exists {
		return nil
	}

	now := time.Now()
	_, err = client.ExecContext(
		ctx,
		`INSERT INTO groups (
			name, description, platform, status, subscription_type,
			rate_multiplier, is_exclusive, allow_image_generation,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		name,
		simpleModeDefaultGroupDescription,
		platform,
		service.StatusActive,
		service.SubscriptionTypeStandard,
		1.0,
		false,
		platform == service.PlatformGrok,
		now,
		now,
	)
	if err != nil {
		if isUniqueConstraintViolation(err) || dbent.IsConstraintError(err) {
			// Concurrent server startups may race on creation; treat as success.
			return nil
		}
		return fmt.Errorf("create default group %s: %w", name, err)
	}
	return nil
}

func backfillSimpleModeGrokDefaultImageGeneration(ctx context.Context, client *dbent.Client) error {
	_, err := client.ExecContext(
		ctx,
		`UPDATE groups
		 SET allow_image_generation = $1, updated_at = $2
		 WHERE name = $3
		   AND platform = $4
		   AND description = $5
		   AND status = $6
		   AND allow_image_generation = $7
		   AND deleted_at IS NULL`,
		true,
		time.Now(),
		service.PlatformGrok+"-default",
		service.PlatformGrok,
		simpleModeDefaultGroupDescription,
		service.StatusActive,
		false,
	)
	if err != nil {
		return fmt.Errorf("backfill auto-created grok default image generation: %w", err)
	}
	return nil
}
