-- Every file here runs at each start, in name order, so each statement must be
-- safe to repeat.
CREATE TABLE IF NOT EXISTS orders (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sku        text        NOT NULL,
    quantity   integer     NOT NULL CHECK (quantity > 0),
    total      bigint      NOT NULL, -- in cents
    created_at timestamptz NOT NULL DEFAULT now()
);
