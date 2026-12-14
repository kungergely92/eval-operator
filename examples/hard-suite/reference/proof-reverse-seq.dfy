function Rev(s: seq<int>): seq<int>
{
  if |s| == 0 then [] else Rev(s[1..]) + [s[0]]
}

lemma RevAppend(t: seq<int>, x: int)
  ensures Rev(t + [x]) == [x] + Rev(t)
{
  if |t| == 0 {
    assert t + [x] == [x];
  } else {
    assert (t + [x])[1..] == t[1..] + [x];
    RevAppend(t[1..], x);
  }
}

method ReverseSeq(s: seq<int>) returns (r: seq<int>)
  ensures r == Rev(s)
{
  r := [];
  var i := 0;
  while i < |s|
    invariant 0 <= i <= |s|
    invariant r == Rev(s[..i])
  {
    assert s[..i + 1] == s[..i] + [s[i]];
    RevAppend(s[..i], s[i]);
    r := [s[i]] + r;
    i := i + 1;
  }
  assert s[..|s|] == s;
}
