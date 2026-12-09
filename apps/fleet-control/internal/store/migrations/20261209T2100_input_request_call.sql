-- The stored call of an input request (okter-design part 5 step 6, 14.2): the server and route it goes to,
-- and the arguments as the exact canonical JCS bytes the hash covers. JSONB would reorder keys and
-- reformat numbers, so resume would send other bytes than were approved. No rows exist before the
-- gateway's consume lands (F162), so NOT NULL needs no default.
ALTER TABLE agent_input_requests
    ALTER COLUMN arguments TYPE TEXT USING arguments::text,
    ADD COLUMN server TEXT NOT NULL,
    ADD COLUMN route TEXT NOT NULL;
