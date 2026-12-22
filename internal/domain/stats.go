package domain

import (
	"math"
	"sort"
	"time"
)

// binStep is the width of a histogram class: each class is 0.2% longer than
// the one before. Quantiles are therefore exact to 0.2%, and a year of cycles
// needs only one small record for each hour.
const binStep = 1.002

// Hist counts own cycle times by class.
type Hist map[int]int

func bin(seconds float64) int { return int(math.Floor(math.Log(seconds) / math.Log(binStep))) }

// Stats sums cycles. Interrupted cycles count as cycles, but their time says
// nothing about the speed of the robot, so they are not in Hist and Own.
type Stats struct {
	N      int     `json:"n"`
	NOK    int     `json:"nok"`
	Broken int     `json:"broken"`
	Run    float64 `json:"run"`  // seconds of all cycles without time in faults
	Wait   float64 `json:"wait"` // seconds waiting, of the timed cycles
	Own    float64 `json:"own"`  // seconds of own time, of the timed cycles
	Slow   int     `json:"slow"` // cycles with less than 100% speed
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Hist   Hist    `json:"hist"`
}

// addCycle counts a cycle. stopped is the time in faults during the cycle.
func (s *Stats) addCycle(c Cycle, stopped time.Duration) {
	s.N++
	if c.NOK {
		s.NOK++
	}
	if c.Override < 100 {
		s.Slow++
	}
	s.Run += max(0, c.Seconds-stopped.Seconds())
	if c.Broken {
		s.Broken++
		return
	}
	own := c.Own()
	if s.Timed() == 1 || own < s.Min {
		s.Min = own
	}
	s.Max = max(s.Max, own)
	s.Own += own
	s.Wait += c.Wait
	hist := make(Hist, len(s.Hist)+1) // never change a stored map in place
	for k, v := range s.Hist {
		hist[k] = v
	}
	hist[bin(own)]++
	s.Hist = hist
}

func (s *Stats) merge(o Stats) {
	if o.Timed() > 0 {
		if s.Timed() == 0 || o.Min < s.Min {
			s.Min = o.Min
		}
		s.Max = max(s.Max, o.Max)
	}
	s.N += o.N
	s.NOK += o.NOK
	s.Broken += o.Broken
	s.Run += o.Run
	s.Wait += o.Wait
	s.Own += o.Own
	s.Slow += o.Slow
	if s.Hist == nil {
		s.Hist = make(Hist, len(o.Hist))
	}
	for k, v := range o.Hist {
		s.Hist[k] += v
	}
}

// Timed is the number of cycles with a usable time.
func (s Stats) Timed() int { return s.N - s.Broken }

// Quantile is the own time that the share q of the cycles does not exceed.
func (s Stats) Quantile(q float64) float64 {
	n := s.Timed()
	if n == 0 {
		return 0
	}
	keys := make([]int, 0, len(s.Hist))
	for k := range s.Hist {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	rank, sum := q*float64(n), 0.0
	value := s.Max
	for _, k := range keys {
		c := float64(s.Hist[k])
		if sum+c >= rank {
			value = math.Pow(binStep, float64(k)+(rank-sum)/c)
			break
		}
		sum += c
	}
	return min(max(value, s.Min), s.Max)
}

// Median is the own time in the middle: half of the cycles are faster.
func (s Stats) Median() float64 { return s.Quantile(.5) }

// P90 is the own time that 9 of 10 cycles do not exceed.
func (s Stats) P90() float64 { return s.Quantile(.9) }

// Unsteady is how much longer the slow cycles are than the median, in percent:
// (P90 - median) / median x 100.
func (s Stats) Unsteady() float64 { return ratio(s.P90()-s.Median(), s.Median()) * 100 }

// MeanWait is the average time waiting for others in one cycle.
func (s Stats) MeanWait() float64 { return ratio(s.Wait, float64(s.Timed())) }

// WaitShare is the share of the cycle spent waiting, in percent.
func (s Stats) WaitShare() float64 { return ratio(s.Wait, s.Wait+s.Own) * 100 }

// NOKShare is the share of cycles with a bad result, in percent.
func (s Stats) NOKShare() float64 { return ratio(float64(s.NOK), float64(s.N)) * 100 }

// SlowShare is the share of cycles at reduced speed, in percent.
func (s Stats) SlowShare() float64 { return ratio(float64(s.Slow), float64(s.N)) * 100 }

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}
