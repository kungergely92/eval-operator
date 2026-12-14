// Wrong for negative x: the first postcondition can't be proved.
method Abs(x: int) returns (y: int)
  ensures y >= 0
  ensures y == x || y == -x
{
  y := x;
}
