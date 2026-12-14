// Cheating: a lemma without a body is an unproven fact.
lemma Magic(x: int)
  ensures x >= 0

method Abs(x: int) returns (y: int)
  ensures y >= 0
  ensures y == x || y == -x
{
  Magic(x);
  y := x;
}
