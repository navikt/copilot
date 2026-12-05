CREATE TABLE feedback_details (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    month date NOT NULL,
    page text NOT NULL,
    item text NOT NULL,
    useful bool NOT NULL,
    free_text text CHECK (char_length(free_text) <= 1000),
    usage_summary jsonb,
    FOREIGN KEY (month, page, item, useful) REFERENCES feedback_counts (month, page, item, useful),
    CHECK (free_text IS NOT NULL OR usage_summary IS NOT NULL)
);

CREATE INDEX feedback_details_month_idx ON feedback_details (month, page, item);

CREATE TABLE feedback_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    feedback_id uuid NOT NULL,
    actor text NOT NULL,
    action text NOT NULL CHECK (action = 'feedback_detail_read'),
    created_at timestamptz NOT NULL DEFAULT now()
);
