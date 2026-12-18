package main

import (
	"context"
	"log"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
)

func main() {
	cfg := config.Load()
	ctx := context.Background()

	pool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("failed to connect to database for seeding: %v", err)
	}
	defer pool.Close()

	if err := database.RunMigrations(ctx, pool, "migrations"); err != nil {
		log.Fatalf("failed to run migrations before seeding: %v", err)
	}

	log.Printf("running database seeder...")
	if err := database.SeedAll(ctx, pool); err != nil {
		log.Fatalf("failed to seed database: %v", err)
	}

	log.Printf("database seeding completed successfully")
}
