-- Anonymous page and coaching-tip feedback counters (issue #3412).
-- No user identity, IP address, free text or timestamp beyond the month.

CREATE TABLE feedback_counts (
    month  date   NOT NULL,
    page   text   NOT NULL,
    item   text   NOT NULL DEFAULT '',
    useful bool   NOT NULL,
    count  bigint NOT NULL DEFAULT 0 CHECK (count >= 0),
    PRIMARY KEY (month, page, item, useful)
);
