// Missing semicolon and a misspelled keyword.
method Abs(x: int) returns (y: int)
  ensures y >= 0
{
  iff x < 0 { y := -x } else { y := x; }
}
