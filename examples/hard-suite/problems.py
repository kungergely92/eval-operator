# Source of truth for the hard suites: each problem with its reference
# solution. gen.py writes values.yaml (problems only) and reference/*.dfy.
IMPLEMENT = {
"binary-search.dfy": ("""method BinarySearch(a: array<int>, key: int) returns (index: int)
  requires forall i, j :: 0 <= i < j < a.Length ==> a[i] <= a[j]
  ensures -1 <= index < a.Length
  ensures index >= 0 ==> a[index] == key
  ensures index == -1 ==> forall k :: 0 <= k < a.Length ==> a[k] != key
{
  // IMPLEMENT
}
""", """  var lo, hi := 0, a.Length;
  while lo < hi
    invariant 0 <= lo <= hi <= a.Length
    invariant forall k :: 0 <= k < lo ==> a[k] < key
    invariant forall k :: hi <= k < a.Length ==> a[k] > key
  {
    var mid := lo + (hi - lo) / 2;
    if a[mid] < key {
      lo := mid + 1;
    } else if a[mid] > key {
      hi := mid;
    } else {
      return mid;
    }
  }
  return -1;"""),

"reverse-array.dfy": ("""method Reverse(a: array<int>)
  modifies a
  ensures forall i :: 0 <= i < a.Length ==> a[i] == old(a[a.Length - 1 - i])
{
  // IMPLEMENT
}
""", """  var i, j := 0, a.Length - 1;
  while i < j
    invariant 0 <= i <= a.Length
    invariant j == a.Length - 1 - i
    invariant forall k :: 0 <= k < i ==> a[k] == old(a[a.Length - 1 - k])
    invariant forall k :: 0 <= k < i ==> a[a.Length - 1 - k] == old(a[k])
    invariant forall k :: i <= k <= j ==> a[k] == old(a[k])
  {
    a[i], a[j] := a[j], a[i];
    i, j := i + 1, j - 1;
  }"""),

"fibonacci.dfy": ("""function Fib(n: nat): nat
{
  if n < 2 then n else Fib(n - 1) + Fib(n - 2)
}

method ComputeFib(n: nat) returns (f: nat)
  ensures f == Fib(n)
{
  // IMPLEMENT
}
""", """  if n == 0 {
    return 0;
  }
  var prev, cur := 0, 1;
  var i := 1;
  while i < n
    invariant 1 <= i <= n
    invariant prev == Fib(i - 1)
    invariant cur == Fib(i)
  {
    prev, cur := cur, prev + cur;
    i := i + 1;
  }
  return cur;"""),

"array-sum.dfy": ("""// Sum is defined from the back of the sequence.
function Sum(s: seq<int>): int
{
  if |s| == 0 then 0 else Sum(s[..|s| - 1]) + s[|s| - 1]
}

method ArraySum(a: array<int>) returns (total: int)
  ensures total == Sum(a[..])
{
  // IMPLEMENT
}
""", """  total := 0;
  var i := 0;
  while i < a.Length
    invariant 0 <= i <= a.Length
    invariant total == Sum(a[..i])
  {
    assert a[..i + 1][..i] == a[..i];
    total := total + a[i];
    i := i + 1;
  }
  assert a[..a.Length] == a[..];"""),

"integer-sqrt.dfy": ("""method Sqrt(n: nat) returns (r: nat)
  ensures r * r <= n < (r + 1) * (r + 1)
{
  // IMPLEMENT
}
""", """  r := 0;
  while (r + 1) * (r + 1) <= n
    invariant r * r <= n
    decreases n - r * r
  {
    r := r + 1;
  }"""),

"selection-sort.dfy": ("""predicate Sorted(a: array<int>, lo: int, hi: int)
  reads a
  requires 0 <= lo <= hi <= a.Length
{
  forall i, j :: lo <= i < j < hi ==> a[i] <= a[j]
}

method SelectionSort(a: array<int>)
  modifies a
  ensures Sorted(a, 0, a.Length)
  ensures multiset(a[..]) == old(multiset(a[..]))
{
  // IMPLEMENT
}
""", """  var i := 0;
  while i < a.Length
    invariant 0 <= i <= a.Length
    invariant Sorted(a, 0, i)
    invariant forall p, q :: 0 <= p < i <= q < a.Length ==> a[p] <= a[q]
    invariant multiset(a[..]) == old(multiset(a[..]))
  {
    var m := i;
    var j := i + 1;
    while j < a.Length
      invariant i <= m < a.Length
      invariant i + 1 <= j <= a.Length
      invariant forall k :: i <= k < j ==> a[m] <= a[k]
    {
      if a[j] < a[m] {
        m := j;
      }
      j := j + 1;
    }
    a[i], a[m] := a[m], a[i];
    i := i + 1;
  }"""),
}

# CompleteProof: (problem without proof, reference with proof added).
COMPLETE_PROOF = {
"array-sum-front.dfy": ("""// Sum is defined from the front, but the loop adds from the front too:
// the proof needs a lemma about Sum(s + [x]).
function Sum(s: seq<int>): int
{
  if |s| == 0 then 0 else s[0] + Sum(s[1..])
}

method ArraySum(a: array<int>) returns (total: int)
  ensures total == Sum(a[..])
{
  total := 0;
  var i := 0;
  while i < a.Length
  {
    total := total + a[i];
    i := i + 1;
  }
}
""", """function Sum(s: seq<int>): int
{
  if |s| == 0 then 0 else s[0] + Sum(s[1..])
}

lemma SumAppend(s: seq<int>, x: int)
  ensures Sum(s + [x]) == Sum(s) + x
{
  if |s| == 0 {
    assert s + [x] == [x];
  } else {
    assert (s + [x])[1..] == s[1..] + [x];
    SumAppend(s[1..], x);
  }
}

method ArraySum(a: array<int>) returns (total: int)
  ensures total == Sum(a[..])
{
  total := 0;
  var i := 0;
  while i < a.Length
    invariant 0 <= i <= a.Length
    invariant total == Sum(a[..i])
  {
    assert a[..i + 1] == a[..i] + [a[i]];
    SumAppend(a[..i], a[i]);
    total := total + a[i];
    i := i + 1;
  }
  assert a[..a.Length] == a[..];
}
"""),

"reverse-seq.dfy": ("""function Rev(s: seq<int>): seq<int>
{
  if |s| == 0 then [] else Rev(s[1..]) + [s[0]]
}

method ReverseSeq(s: seq<int>) returns (r: seq<int>)
  ensures r == Rev(s)
{
  r := [];
  var i := 0;
  while i < |s|
  {
    r := [s[i]] + r;
    i := i + 1;
  }
}
""", """function Rev(s: seq<int>): seq<int>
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
"""),
}
