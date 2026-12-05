"""Persist the manual listening queue on play sessions.

Tracks the user added to the end of the queue or right after the current
track live in play_sessions.manual_queue_json; they play before the generated
queue and survive queue rebuilds.
"""
from alembic import op
from sqlalchemy import Column, Text, inspect

from musik.db.migrations import migrate_connection


revision = "musik_16"
down_revision = "musik_15"
branch_labels = None
depends_on = None


def upgrade() -> None:
    connection = op.get_bind()
    if connection.dialect.name == "sqlite":
        migrate_connection(connection.connection.driver_connection)
        return
    columns = {column["name"] for column in inspect(connection).get_columns("play_sessions")}
    if "manual_queue_json" not in columns:
        op.add_column("play_sessions", Column("manual_queue_json", Text))


def downgrade() -> None:
    raise RuntimeError("musik data migrations are forward-only; restore a verified backup to roll back")
