-- Finds the old names of an id: their rows name its current host in moved_to.
CREATE INDEX users_moved_to ON users (moved_to) WHERE moved_to IS NOT NULL;
