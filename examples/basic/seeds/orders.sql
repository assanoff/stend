-- Orders that exist before a test: tests/04.list/suite.conf names this file.
INSERT INTO orders (sku, quantity, total) VALUES
    ('tea',    1,  450),
    ('coffee', 2, 1800),
    ('tea',    3, 1350);
