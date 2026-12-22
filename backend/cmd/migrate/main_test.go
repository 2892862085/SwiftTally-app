package main

import "testing"

func TestSplitTriggerFunction(t *testing.T) {
	statements := splitStatements(`BEGIN;
-- 函数体用 $$ 包围
CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1;
    RETURN NEW;
END;
$$;
CREATE TRIGGER changed AFTER INSERT ON entries FOR EACH ROW EXECUTE FUNCTION f();
COMMIT;`)
	if len(statements) != 2 || statements[1] != "CREATE TRIGGER changed AFTER INSERT ON entries FOR EACH ROW EXECUTE FUNCTION f();" {
		t.Fatalf("unexpected statements: %q", statements)
	}
}
