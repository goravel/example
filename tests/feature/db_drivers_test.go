package feature

import (
	"testing"

	"github.com/goravel/framework/support/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"goravel/app/facades"
	"goravel/tests"
)

func TestDBDrivers(t *testing.T) {
	connections := []string{"postgres", "mysql"}
	if env.IsLinux() {
		connections = append(connections, "sqlserver")
	}

	for _, connection := range connections {
		database, err := facades.Testing().Docker().Database(connection)
		if err != nil {
			panic(err)
		}

		if err := database.Build(); err != nil {
			panic(err)
		}

		if err := database.Ready(); err != nil {
			panic(err)
		}

		facades.Config().Add("database.default", connection)
		facades.Config().Add("database.connections."+connection+".port", database.Config().Port)

		if err := facades.App().Restart(); err != nil {
			panic(err)
		}

		suite.Run(t, &DBTestSuite{})
		suite.Run(t, &OrmTestSuite{})
		suite.Run(t, &MigrationTestSuite{})

		if connection == "mysql" || connection == "postgres" {
			func() {
				scope, err := tests.OverrideConfig(map[string]any{
					"queue.connections.database.connection": connection,
					"app.disabled_runners":                  []string{"goravel:queue", "app:queue:database", "app:queue:test"},
				})
				if scope != nil {
					defer func() {
						if err := scope.Restore(); err != nil {
							panic(err)
						}
					}()
				}
				if err != nil {
					panic(err)
				}

				t.Run("QueueClaimTestSuite", func(t *testing.T) {
					suite.Run(t, &QueueClaimTestSuite{})
				})
			}()
		}

		facades.Config().Add("database.default", "sqlite")
		if err := facades.App().Restart(); err != nil {
			panic(err)
		}

		assert.NoError(t, database.Shutdown())
	}
}
